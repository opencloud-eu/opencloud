// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocmshareprovider

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocm "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	storage "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/reva/v3/internal/http/services/ocmd"
	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/client"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/httpsig"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/notification/peer"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/share"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/status"
	"github.com/opencloud-eu/reva/v3/pkg/utils"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"
)

type notificationSender struct {
	domain  string
	peers   *peer.Client
	key     *httpsig.Key
	timeout time.Duration
	strict  bool
}

type outboundNotification struct {
	peer         string
	endpoint     *url.URL
	signed       bool
	resourceType string
}

func newNotificationSender(c *config, log *zerolog.Logger) (*notificationSender, error) {
	switch c.NotificationsSignatureMode {
	case "", "permissive", "strict":
	default:
		return nil, errors.New("notifications_signature_mode must be permissive or strict")
	}
	strict := c.NotificationsSignatureMode == "strict"
	if !c.StandardNotifications && !strict {
		return nil, nil
	}
	sender := &notificationSender{timeout: time.Duration(c.ClientTimeout) * time.Second, strict: strict}
	if !c.StandardNotifications {
		return sender, nil
	}
	if sender.timeout <= 0 {
		return nil, errors.New("standard_notifications requires a positive client_timeout")
	}
	var err error
	sender.domain, err = providerdomain.CanonicalOCMHost(c.ProviderDomain)
	if err != nil {
		return nil, errors.New("standard_notifications requires a valid provider_domain")
	}
	if _, err := peer.ParseURL("https://" + sender.domain); err != nil {
		return nil, errors.New("standard_notifications requires a valid provider_domain")
	}
	sender.peers, err = peer.New(c.ClientInsecure, sender.timeout, c.NotificationPrivatePeers)
	if err != nil {
		return nil, err
	}
	if c.HTTPSigKeyFile != "" {
		sender.key, err = httpsig.LoadKey(c.HTTPSigKeyFile)
		if err != nil {
			return nil, errors.New("could not load OCM signing key from http_sig_key_file")
		}
		log.Info().Str("kid", sender.key.ID).Msg("Loaded OCM notification signing key")
	} else {
		log.Warn().Msg("Set ocmshareprovider.http_sig_key_file to enable standard notification delivery")
	}
	return sender, nil
}

func shareIDReference(sh *ocm.Share) *ocm.ShareReference {
	return &ocm.ShareReference{Spec: &ocm.ShareReference_Id{Id: sh.GetId()}}
}

func (s *service) prepareNotification(ctx context.Context, sh *ocm.Share, needResourceType bool) (*outboundNotification, error) {
	if s.notifications.peers == nil {
		return nil, errors.New("strict OCM notification policy requires standard_notifications")
	}
	g, err := s.gatewaySelector.Next()
	if err != nil {
		return nil, errors.New("could not contact the OCM gateway")
	}
	return s.notifications.prepare(ctx, g, sh, needResourceType)
}

func (s *notificationSender) prepare(ctx context.Context, g gateway.GatewayAPIClient, sh *ocm.Share, needResourceType bool) (*outboundNotification, error) {
	grantee := sh.GetGrantee().GetUserId()
	domain, err := providerdomain.CanonicalOCMHost(grantee.GetIdp())
	if err != nil || grantee.GetOpaqueId() == "" || sh.GetId().GetOpaqueId() == "" {
		return nil, errors.New("OCM notification requires a user grantee and share ID")
	}
	discovery, err := s.peers.Discover(ctx, domain)
	if err != nil {
		return nil, errors.New("could not discover the OCM notification peer over HTTPS")
	}
	endpoint, err := s.peers.Endpoint(ctx, domain, discovery.Endpoint, g)
	if err != nil {
		return nil, errors.New("OCM discovery advertised an unauthorized notification endpoint")
	}
	if s.key == nil {
		return nil, errors.New("OCM notification signing key is unavailable")
	}
	if slices.Contains(discovery.Capabilities, "notifications") {
		notice := &outboundNotification{peer: domain, endpoint: endpoint, signed: true}
		if !needResourceType {
			return notice, nil
		}
		resource := sh.GetResourceId()
		if resource.GetOpaqueId() == "" {
			return nil, errors.New("OCM notification requires a resource ID")
		}
		stat, err := g.Stat(ctx, &storage.StatRequest{Ref: &storage.Reference{ResourceId: resource}})
		if err != nil || stat.GetStatus().GetCode() != rpc.Code_CODE_OK {
			return nil, errors.New("could not stat the shared resource for the OCM notification")
		}
		resourceType := getResourceType(stat.GetInfo())
		if resourceType == "unknown" {
			return nil, errors.New("OCM notification requires a file or folder")
		}
		notice.resourceType = resourceType
		return notice, nil
	}

	if s.strict || slices.Contains(discovery.Capabilities, "http-sig") || slices.Contains(discovery.Capabilities, "http-request-signatures") ||
		slices.Contains(discovery.Criteria, "must-use-http-sig") || slices.Contains(discovery.Criteria, "http-request-signatures") {
		return nil, errors.New("OCM peer has no usable signed notification endpoint")
	}
	// Use directory entries directly, as GetInfoByDomain can synthesize
	// an entry from a regex match.
	info, err := g.ListAllProviders(ctx, &ocmprovider.ListAllProvidersRequest{})
	if err != nil || info.GetStatus().GetCode() != rpc.Code_CODE_OK {
		return nil, errors.New("could not read the OCM provider directory")
	}
	var listed *ocmprovider.ProviderInfo
	for _, entry := range info.GetProviders() {
		entryDomain, _ := providerdomain.CanonicalOCMHost(entry.GetDomain())
		if entryDomain == domain {
			if listed != nil {
				return nil, errors.New("OCM peer has ambiguous legacy notification routes")
			}
			listed = entry
		}
	}
	legacyEndpoint, err := getOCMEndpoint(listed)
	if err != nil {
		return nil, errors.New("OCM peer has no configured legacy notification endpoint")
	}
	endpoint, err = s.peers.Endpoint(ctx, domain, legacyEndpoint, g)
	if err != nil {
		return nil, errors.New("OCM peer has no authorized HTTPS legacy notification endpoint")
	}
	return &outboundNotification{peer: domain, endpoint: endpoint}, nil
}

func webDAVPermissions(permissions *storage.ResourcePermissions) []string {
	var perms []string
	if permissions.GetInitiateFileDownload() {
		perms = append(perms, "read")
	}
	if permissions.GetInitiateFileUpload() {
		perms = append(perms, "write")
	}
	return perms
}

var errUnrepresentablePermissions = errors.New("this WebDAV permission set cannot be conveyed to the federated peer")

// standardWebDAVPermissions accepts only snapshots whose read and write
// operations can be represented by the common OCM WebDAV vocabulary.
func standardWebDAVPermissions(native *storage.ResourcePermissions, resourceType string) ([]string, error) {
	if resourceType != "file" && resourceType != "folder" {
		return nil, errUnrepresentablePermissions
	}
	// Upload-only grants have no supported snapshot. For files the decoder
	// below maps read and write to the native File Editor permissions.
	if native.GetInitiateFileUpload() && !native.GetInitiateFileDownload() {
		return nil, errUnrepresentablePermissions
	}
	permissions := append([]string{}, webDAVPermissions(native)...)

	comparable := &storage.ResourcePermissions{}
	if native != nil {
		comparable = proto.CloneOf(native)
		// Listing grants and reading/restoring versions are sender-local role options.
		comparable.ListGrants = false
		comparable.ListFileVersions = false
		comparable.RestoreFileVersion = false
	}
	opaque := utils.AppendPlainToOpaque(&typespb.Opaque{}, "resourceType", resourceType)
	expected := (&ocmd.WebDAV{Permissions: permissions}).ToOCMProtocol(opaque).GetWebdavOptions().GetPermissions().GetPermissions()
	if !proto.Equal(expected, comparable) {
		return nil, errUnrepresentablePermissions
	}
	return permissions, nil
}

// notificationPermissions projects the candidate WebDAV methods onto one standard snapshot.
func notificationPermissions(sh *ocm.Share, resourceType string) ([]string, error) {
	var perms []string
	for _, method := range sh.GetAccessMethods() {
		if webdav := method.GetWebdavOptions(); webdav != nil {
			current, err := standardWebDAVPermissions(webdav.GetPermissions(), resourceType)
			if err != nil || (perms != nil && !slices.Equal(perms, current)) {
				return nil, errUnrepresentablePermissions
			}
			perms = current
		}
	}
	return perms, nil
}

func (s *service) sendNotification(ctx context.Context, notice *outboundNotification, kind string, sh *ocm.Share, permissions *[]string) client.DeliveryOutcome {
	sender := s.notifications
	hc := sender.peers.HTTPClient(notice.peer)
	defer hc.CloseIdleConnections()

	var outcome client.DeliveryOutcome
	var err error
	if !notice.signed {
		outcome, err = client.NotifyLegacyPeer(ctx, hc, notice.endpoint, s.legacyNotification(ctx, kind, sh))
	} else {
		file := client.StandardNotificationFile{ProviderID: sh.GetId().GetOpaqueId(), Permissions: permissions}
		outcome, err = client.NotifySignedPeer(ctx, hc, notice.endpoint, sender.key, client.StandardNotification{
			NotificationType: kind,
			SenderDomain:     sender.domain,
			ResourceType:     notice.resourceType,
			ShareType:        "user",
			Notification:     client.StandardNotificationPayload{File: file},
		})
	}
	if err != nil {
		appctx.GetLogger(ctx).Warn().Str("share_id", sh.GetId().GetOpaqueId()).
			Str("peer", notice.peer).Str("outcome", string(outcome)).Msg(err.Error())
	}
	return outcome
}

func shareUpdateWarning(ctx context.Context, sh *ocm.Share, warning string) *ocm.UpdateOCMShareResponse {
	appctx.GetLogger(ctx).Warn().Str("share_id", sh.GetId().GetOpaqueId()).Msg(warning)
	return &ocm.UpdateOCMShareResponse{
		Status: status.NewOK(ctx),
		Opaque: utils.AppendPlainToOpaque(&typespb.Opaque{}, client.NotificationWarningKey, warning),
	}
}

func (s *service) updateWithNotification(ctx context.Context, user *userpb.User, req *ocm.UpdateOCMShareRequest, repository share.VersionedRepository) (*ocm.UpdateOCMShareResponse, error) {
	if req.GetRef().GetToken() != "" {
		return &ocm.UpdateOCMShareResponse{Status: status.NewNotFound(ctx, "share does not exist")}, nil
	}
	current, err := s.repo.GetShare(ctx, user, req.Ref)
	if err != nil {
		return shareUpdateError(ctx, err), nil
	}
	noticeCtx, cancel := context.WithTimeout(ctx, s.notifications.timeout)
	defer cancel()

	permissionUpdate := slices.ContainsFunc(req.GetField(), func(field *ocm.UpdateOCMShareRequest_UpdateField) bool {
		return field.GetAccessMethods() != nil
	})
	notice, err := s.prepareNotification(noticeCtx, current, permissionUpdate)
	if err != nil {
		return &ocm.UpdateOCMShareResponse{Status: status.NewInternal(ctx, err.Error())}, nil
	}

	ref := shareIDReference(current)
	if notice.signed && !permissionUpdate {
		// Standard notifications carry permission snapshots. Expiry is local.
		if _, _, err := repository.UpdateShareWithPrevious(noticeCtx, user, ref, req.Field...); err != nil {
			return shareUpdateError(ctx, err), nil
		}
		return &ocm.UpdateOCMShareResponse{Status: status.NewOK(ctx)}, nil
	}

	var previous, written *ocm.Share
	var permissions *[]string
	if !notice.signed {
		previous, written, err = repository.UpdateShareWithPrevious(noticeCtx, user, ref, req.Field...)
	} else {
		validating, ok := repository.(share.ValidatingVersionedRepository)
		if !ok {
			return &ocm.UpdateOCMShareResponse{Status: status.NewUnimplemented(ctx, nil, "signed OCM permission updates require repository validation")}, nil
		}
		previous, written, err = validating.UpdateShareWithValidation(noticeCtx, user, ref, func(before, candidate *ocm.Share) error {
			perms, err := notificationPermissions(candidate, notice.resourceType)
			if err != nil {
				return err
			}
			if perms != nil {
				permissions = &perms
				return nil
			}
			if slices.ContainsFunc(before.GetAccessMethods(), func(method *ocm.AccessMethod) bool {
				return method.GetWebdavOptions() != nil
			}) {
				return errUnrepresentablePermissions
			}
			return nil
		}, req.Field...)
	}
	if errors.Is(err, errUnrepresentablePermissions) {
		return &ocm.UpdateOCMShareResponse{Status: status.NewInvalidArg(ctx, err.Error())}, nil
	}
	if err != nil {
		return shareUpdateError(ctx, err), nil
	}
	if notice.signed && permissions == nil {
		return shareUpdateWarning(ctx, written, "OCM standard notifications cannot convey a Webapp permission change"), nil
	}
	outcome := s.sendNotification(noticeCtx, notice, client.SHARE_CHANGE_PERMISSION, written, permissions)
	return finishVersionedShareUpdate(ctx, user, repository, written, previous, outcome), nil
}
