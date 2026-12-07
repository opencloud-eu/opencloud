package service

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"text/template"
	"time"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	invitepb "github.com/cs3org/go-cs3apis/cs3/ocm/invite/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	collaboration "github.com/cs3org/go-cs3apis/cs3/sharing/collaboration/v1beta1"
	storageprovider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/events"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/invite"
	ocmuser "github.com/opencloud-eu/reva/v3/pkg/ocm/user"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/reva/v3/pkg/storagespace"
	"github.com/opencloud-eu/reva/v3/pkg/utils"

	ocEvents "github.com/opencloud-eu/opencloud/pkg/events"
	"github.com/opencloud-eu/opencloud/pkg/l10n"
	"github.com/opencloud-eu/opencloud/pkg/log"
)

//go:embed l10n/locale
var _translationFS embed.FS

var (
	_resourceTypeResource = "resource"
	_resourceTypeSpace    = "storagespace"
	_resourceTypeShare    = "share"
	_resourceTypeContact  = "contact"
	_resourceTypeGlobal   = "global"

	_domain = "userlog"

	// _ocmUserLookupTimeout limits how long converting a notification waits for the invite manager
	_ocmUserLookupTimeout = 5 * time.Second

	// _hostname matches a domain name or an IPv4 address, with an optional port
	_hostname = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*(:[0-9]{1,5})?$`)
)

// OC10Notification is the oc10 style representation of an event
// some fields are left out for simplicity
type OC10Notification struct {
	EventID        string         `json:"notification_id"`
	Service        string         `json:"app"`
	UserName       string         `json:"user"`
	Timestamp      string         `json:"datetime"`
	ResourceID     string         `json:"object_id"`
	ResourceType   string         `json:"object_type"`
	Subject        string         `json:"subject"`
	SubjectRaw     string         `json:"subjectRich"`
	Message        string         `json:"message"`
	MessageRaw     string         `json:"messageRich"`
	MessageDetails map[string]any `json:"messageRichParameters"`
}

// Converter is responsible for converting eventhistory events to OC10Notifications
type Converter struct {
	locale                string
	gatewaySelector       pool.Selectable[gateway.GatewayAPIClient]
	serviceName           string
	translationPath       string
	defaultLanguage       string
	serviceAccountContext context.Context
	logger                log.Logger

	// cached within one request not to query other service too much
	spaces    map[string]*storageprovider.StorageSpace
	users     map[string]*user.User
	resources map[string]*storageprovider.ResourceInfo
}

// NewConverter returns a new Converter
func NewConverter(ctx context.Context, loc string, gatewaySelector pool.Selectable[gateway.GatewayAPIClient], name, translationPath, defaultLanguage string, logger log.Logger) *Converter {
	return &Converter{
		locale:                loc,
		gatewaySelector:       gatewaySelector,
		serviceName:           name,
		translationPath:       translationPath,
		defaultLanguage:       defaultLanguage,
		serviceAccountContext: ctx,
		logger:                logger,
		spaces:                make(map[string]*storageprovider.StorageSpace),
		users:                 make(map[string]*user.User),
		resources:             make(map[string]*storageprovider.ResourceInfo),
	}
}

// ConvertEvent converts an eventhistory event to an OC10Notification
func (c *Converter) ConvertEvent(eventid string, event any) (OC10Notification, error) {
	switch ev := event.(type) {
	default:
		return OC10Notification{}, fmt.Errorf("unknown event type: %T", ev)
	// file related
	case events.PostprocessingStepFinished:
		switch ev.FinishedStep {
		case events.PPStepAntivirus:
			res := ev.Result.(events.VirusscanResult)
			return c.virusMessage(eventid, VirusFound, ev.ExecutingUser, res.ResourceID, ev.Filename, res.Description, res.Scandate)
		case events.PPStepPolicies:
			return c.policiesMessage(eventid, PoliciesEnforced, ev.ExecutingUser, ev.Filename, time.Now())
		default:
			return OC10Notification{}, fmt.Errorf("unknown postprocessing step: %s", ev.FinishedStep)
		}

	// space related
	case events.SpaceDisabled:
		return c.spaceMessage(eventid, SpaceDisabled, ev.Executant, ev.ID.GetOpaqueId(), ev.Timestamp)
	case events.SpaceDeleted:
		return c.spaceDeletedMessage(eventid, ev.Executant, ev.ID.GetOpaqueId(), ev.SpaceName, ev.Timestamp)
	case events.SpaceShared:
		return c.spaceMessage(eventid, SpaceShared, ev.Executant, ev.ID.GetOpaqueId(), ev.Timestamp)
	case events.SpaceUnshared:
		return c.spaceMessage(eventid, SpaceUnshared, ev.Executant, ev.ID.GetOpaqueId(), ev.Timestamp)
	case events.SpaceMembershipExpired:
		return c.spaceMembershipExpiredMessage(eventid, SpaceMembershipExpired, ev.SpaceID.GetOpaqueId(), ev.ExpiredAt)

	// share related
	case events.ShareCreated:
		return c.shareMessage(eventid, ShareCreated, ev.Executant, ev.ItemID, ev.ShareID, utils.TSToTime(ev.CTime))
	case events.ShareExpired:
		return c.shareMessage(eventid, ShareExpired, ev.ShareOwner, ev.ItemID, ev.ShareID, ev.ExpiredAt)
	case events.ShareRemoved:
		return c.shareMessage(eventid, ShareRemoved, ev.Executant, ev.ItemID, ev.ShareID, ev.Timestamp)

	// ocm share related
	case events.OCMCoreShareCreated:
		return c.ocmShareMessage(eventid, ocmShareCreatedTemplates, ev.Executant, ev.GranteeUserID, ev.ShareID, ev.ResourceName, utils.TSToTime(ev.CTime))
	case events.OCMCoreShareUpdated:
		return c.ocmShareMessage(eventid, ocmShareUpdatedTemplates, ev.Executant, ev.Grantee, ev.ShareID, ev.ResourceName, utils.TSToTime(ev.CTime))
	case events.OCMCoreShareDelete:
		return c.ocmShareMessage(eventid, ocmShareRemovedTemplates, ev.Executant, ev.Grantee, ev.ShareID, ev.ResourceName, utils.TSToTime(ev.CTime))
	case events.OCMContactRemoved:
		return c.ocmContactRemovedMessage(eventid, ev.Executant.GetIdp(), utils.TSToTime(ev.Timestamp))

	// misc
	case ocEvents.ResourceMention:
		return c.resourceMention(eventid, Mention, ev.Executant, ev.Ref.GetResourceId(), ev.Timestamp)
	}

}

// ConvertGlobalEvent converts a global event to an OC10Notification
func (c *Converter) ConvertGlobalEvent(typ string, data json.RawMessage) (OC10Notification, error) {
	switch typ {
	default:
		return OC10Notification{}, fmt.Errorf("unknown global event type: %s", typ)
	case "deprovision":
		var dd DeprovisionData
		if err := json.Unmarshal(data, &dd); err != nil {
			return OC10Notification{}, err
		}

		return c.deprovisionMessage(PlatformDeprovision, dd.DeprovisionDate.Format(dd.DeprovisionFormat))
	}

}

func (c *Converter) spaceDeletedMessage(eventid string, executant *user.UserId, spaceid string, spacename string, ts time.Time) (OC10Notification, error) {
	usr, err := c.getUser(context.Background(), executant)
	if err != nil {
		return OC10Notification{}, err
	}

	subj, subjraw, msg, msgraw, err := composeMessage(SpaceDeleted, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"username":  usr.GetDisplayName(),
		"spacename": spacename,
	})
	if err != nil {
		return OC10Notification{}, err
	}

	space := &storageprovider.StorageSpace{Id: &storageprovider.StorageSpaceId{OpaqueId: spaceid}, Name: spacename}

	return OC10Notification{
		EventID:        eventid,
		Service:        c.serviceName,
		UserName:       usr.GetUsername(),
		Timestamp:      ts.Format(time.RFC3339Nano),
		ResourceID:     spaceid,
		ResourceType:   _resourceTypeSpace,
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     msgraw,
		MessageDetails: generateDetails(usr, space, nil, nil),
	}, nil
}

func (c *Converter) spaceMessage(eventid string, nt NotificationTemplate, executant *user.UserId, spaceid string, ts time.Time) (OC10Notification, error) {
	usr, err := c.getUser(context.Background(), executant)
	if err != nil {
		return OC10Notification{}, err
	}

	space, err := c.getSpace(c.serviceAccountContext, spaceid)
	if err != nil {
		return OC10Notification{}, err
	}

	subj, subjraw, msg, msgraw, err := composeMessage(nt, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"username":  usr.GetDisplayName(),
		"spacename": space.GetName(),
	})
	if err != nil {
		return OC10Notification{}, err
	}

	return OC10Notification{
		EventID:        eventid,
		Service:        c.serviceName,
		UserName:       usr.GetUsername(),
		Timestamp:      ts.Format(time.RFC3339Nano),
		ResourceID:     spaceid,
		ResourceType:   _resourceTypeSpace,
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     msgraw,
		MessageDetails: generateDetails(usr, space, nil, nil),
	}, nil
}

func (c *Converter) spaceMembershipExpiredMessage(eventid string, nt NotificationTemplate, spaceid string, ts time.Time) (OC10Notification, error) {
	space, err := c.getSpace(c.serviceAccountContext, spaceid)
	if err != nil {
		return OC10Notification{}, err
	}

	subj, subjraw, msg, msgraw, err := composeMessage(nt, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"spacename": space.GetName(),
	})
	if err != nil {
		return OC10Notification{}, err
	}

	dets := map[string]any{
		"space": map[string]string{
			"id":   space.GetId().GetOpaqueId(),
			"name": space.GetName(),
		},
	}

	return OC10Notification{
		EventID:        eventid,
		Service:        c.serviceName,
		Timestamp:      ts.Format(time.RFC3339Nano),
		ResourceID:     spaceid,
		ResourceType:   _resourceTypeSpace,
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     msgraw,
		MessageDetails: dets,
	}, nil
}

func (c *Converter) resourceMention(eventid string, nt NotificationTemplate, executant *user.UserId, resourceid *storageprovider.ResourceId, ts time.Time) (OC10Notification, error) {
	usr, err := c.getUser(context.Background(), executant)
	if err != nil {
		return OC10Notification{}, err
	}

	info, err := c.getResource(c.serviceAccountContext, resourceid)
	if err != nil {
		return OC10Notification{}, err
	}

	subj, subjraw, msg, msgraw, err := composeMessage(nt, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"username":     usr.GetDisplayName(),
		"resourcename": info.GetName(),
	})
	if err != nil {
		return OC10Notification{}, err
	}

	return OC10Notification{
		EventID:        eventid,
		Service:        c.serviceName,
		UserName:       usr.GetUsername(),
		Timestamp:      ts.Format(time.RFC3339Nano),
		ResourceID:     storagespace.FormatResourceID(info.GetId()),
		ResourceType:   "mention",
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     msgraw,
		MessageDetails: generateDetails(usr, nil, info, nil),
	}, nil
}

func (c *Converter) shareMessage(eventid string, nt NotificationTemplate, executant *user.UserId, resourceid *storageprovider.ResourceId, shareid *collaboration.ShareId, ts time.Time) (OC10Notification, error) {
	usr, err := c.getUser(context.Background(), executant)
	if err != nil {
		return OC10Notification{}, err
	}

	info, err := c.getResource(c.serviceAccountContext, resourceid)
	if err != nil {
		return OC10Notification{}, err
	}

	subj, subjraw, msg, msgraw, err := composeMessage(nt, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"username":     usr.GetDisplayName(),
		"resourcename": info.GetName(),
	})
	if err != nil {
		return OC10Notification{}, err
	}

	return OC10Notification{
		EventID:        eventid,
		Service:        c.serviceName,
		UserName:       usr.GetUsername(),
		Timestamp:      ts.Format(time.RFC3339Nano),
		ResourceID:     storagespace.FormatResourceID(info.GetId()),
		ResourceType:   _resourceTypeShare,
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     msgraw,
		MessageDetails: generateDetails(usr, nil, info, shareid),
	}, nil
}

// ocmShareMessage converts an event about a share received from a federated instance. The
// resource lives on the remote instance, so we only know its name from the event. The resource
// details carry no id, clients would turn it into a link to a local resource.
//
// If the sharer cannot be resolved we name the provider domain of the sharer instead of the
// user. The provider comes from the remote instance and clients render messageRich as HTML, so
// we only use it if it is a plain hostname.
func (c *Converter) ocmShareMessage(eventid string, nts ocmTemplates, sharer *user.UserId, grantee *user.UserId, shareid string, resourcename string, ts time.Time) (OC10Notification, error) {
	usr := c.getOCMUser(sharer, grantee)
	provider := sharer.GetIdp()
	nt := nts.user
	switch {
	case usr != nil:
	case _hostname.MatchString(provider):
		nt = nts.provider
	default:
		c.logger.Warn().Str("provider", provider).Msg("the provider of the federated sharer is no hostname, not naming it in the notification")
		nt = nts.unknown
		provider = ""
	}

	subj, subjraw, msg, msgraw, err := composeMessage(nt, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"username":     usr.GetDisplayName(),
		"resourcename": resourcename,
		"provider":     provider,
	})
	if err != nil {
		return OC10Notification{}, err
	}
	// clients only know how to fill in the rich parameters, so we fill in the provider ourselves.
	// It is a plain hostname, see above, so there is nothing to escape.
	msgraw = strings.ReplaceAll(msgraw, "{provider}", provider)

	details := generateDetails(usr, nil, nil, &collaboration.ShareId{OpaqueId: shareid})
	details["resource"] = map[string]string{"name": resourcename}

	return OC10Notification{
		EventID:        eventid,
		Service:        c.serviceName,
		UserName:       usr.GetUsername(),
		Timestamp:      ts.Format(time.RFC3339Nano),
		ResourceID:     shareid,
		ResourceType:   _resourceTypeShare,
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     msgraw,
		MessageDetails: details,
	}, nil
}

// ocmContactRemovedMessage names only a safe provider authority. The contact
// has already been removed, so rendering needs no directory or contact lookup.
func (c *Converter) ocmContactRemovedMessage(eventid, provider string, ts time.Time) (OC10Notification, error) {
	nt := ContactRemoved
	host, err := invite.ContactProvider(provider)
	if err == nil && _hostname.MatchString(host) {
		nt = ContactRemovedByProvider
	} else {
		host = ""
	}

	subj, subjraw, msg, msgraw, err := composeMessage(nt, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"provider": host,
	})
	if err != nil {
		return OC10Notification{}, err
	}

	return OC10Notification{
		EventID:        eventid,
		Service:        c.serviceName,
		Timestamp:      ts.Format(time.RFC3339Nano),
		ResourceType:   _resourceTypeContact,
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     strings.ReplaceAll(msgraw, "{provider}", host),
		MessageDetails: make(map[string]any),
	}, nil
}

// getOCMUser looks up a federated user the grantee has accepted an invite from. It returns nil
// if the user cannot be resolved, e.g. because the federated connection was deleted. The
// federated id is no help then, it is the remote user id plus the issuer of the remote IdP,
// e.g. "<uuid>@https://cloud.example.org". Failed lookups are cached as well, so we ask only
// once per sharer.
func (c *Converter) getOCMUser(sharer *user.UserId, grantee *user.UserId) *user.User {
	key := ocmuser.FormatOCMUser(sharer)
	if u, ok := c.users[key]; ok {
		return u
	}
	u := c.lookupOCMUser(sharer, grantee)
	c.users[key] = u
	return u
}

func (c *Converter) lookupOCMUser(sharer *user.UserId, grantee *user.UserId) *user.User {
	logger := c.logger.With().Str("sharer", ocmuser.FormatOCMUser(sharer)).Str("grantee", grantee.GetOpaqueId()).Logger()

	gwc, err := c.gatewaySelector.Next()
	if err != nil {
		logger.Error().Err(err).Msg("cannot get gateway client to look up the federated sharer")
		return nil
	}

	// GetAcceptedUser uses the user from the context to find the accepted user. The service
	// account would never match, so we call it without a token and pass the grantee as a filter.
	filter, err := utils.MarshalProtoV1ToJSON(grantee)
	if err != nil {
		logger.Error().Err(err).Msg("cannot marshal the grantee to look up the federated sharer")
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), _ocmUserLookupTimeout)
	defer cancel()
	res, err := gwc.GetAcceptedUser(ctx, &invitepb.GetAcceptedUserRequest{
		RemoteUserId: sharer,
		Opaque: &typespb.Opaque{
			Map: map[string]*typespb.OpaqueEntry{
				"user-filter": {Decoder: "json", Value: filter},
			},
		},
	})
	switch {
	case err != nil:
		logger.Error().Err(err).Msg("cannot look up the federated sharer")
		return nil
	case res.GetStatus().GetCode() == rpc.Code_CODE_NOT_FOUND:
		// e.g. the federated connection was deleted, nothing to worry about
		logger.Debug().Msg("federated sharer not found")
		return nil
	case res.GetStatus().GetCode() != rpc.Code_CODE_OK:
		logger.Error().Str("code", res.GetStatus().GetCode().String()).Str("message", res.GetStatus().GetMessage()).Msg("cannot look up the federated sharer")
		return nil
	}
	return res.GetRemoteUser()
}

func (c *Converter) virusMessage(eventid string, nt NotificationTemplate, executant *user.User, rid *storageprovider.ResourceId, filename string, virus string, ts time.Time) (OC10Notification, error) {
	subj, subjraw, msg, msgraw, err := composeMessage(nt, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"resourcename":     filename,
		"virusdescription": virus,
	})
	if err != nil {
		return OC10Notification{}, err
	}

	dets := map[string]any{
		"resource": map[string]string{
			"name": filename,
		},
		"virus": map[string]any{
			"name":     virus,
			"scandate": ts,
		},
	}

	return OC10Notification{
		EventID:        eventid,
		Service:        c.serviceName,
		UserName:       executant.GetUsername(),
		Timestamp:      ts.Format(time.RFC3339Nano),
		ResourceID:     storagespace.FormatResourceID(rid),
		ResourceType:   _resourceTypeResource,
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     msgraw,
		MessageDetails: dets,
	}, nil
}

func (c *Converter) policiesMessage(eventid string, nt NotificationTemplate, executant *user.User, filename string, ts time.Time) (OC10Notification, error) {
	subj, subjraw, msg, msgraw, err := composeMessage(nt, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"resourcename": filename,
	})
	if err != nil {
		return OC10Notification{}, err
	}

	dets := map[string]any{
		"resource": map[string]string{
			"name": filename,
		},
	}

	return OC10Notification{
		EventID:        eventid,
		Service:        c.serviceName,
		UserName:       executant.GetUsername(),
		Timestamp:      ts.Format(time.RFC3339Nano),
		ResourceType:   _resourceTypeResource,
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     msgraw,
		MessageDetails: dets,
	}, nil
}

func (c *Converter) deprovisionMessage(nt NotificationTemplate, deproDate string) (OC10Notification, error) {
	subj, subjraw, msg, msgraw, err := composeMessage(nt, c.locale, c.defaultLanguage, c.translationPath, map[string]any{
		"date": deproDate,
	})
	if err != nil {
		return OC10Notification{}, err
	}

	return OC10Notification{
		EventID: "deprovision",
		Service: c.serviceName,
		// UserName:       executant.GetUsername(), // TODO: do we need the deprovisioner?
		Timestamp:      time.Now().Format(time.RFC3339Nano), // Fake timestamp? Or we store one with the event?
		ResourceType:   _resourceTypeResource,
		Subject:        subj,
		SubjectRaw:     subjraw,
		Message:        msg,
		MessageRaw:     msgraw,
		MessageDetails: map[string]any{},
	}, nil
}

func (c *Converter) getSpace(ctx context.Context, spaceID string) (*storageprovider.StorageSpace, error) {
	if space, ok := c.spaces[spaceID]; ok {
		return space, nil
	}
	gwc, err := c.gatewaySelector.Next()
	if err != nil {
		return nil, err
	}
	space, err := utils.GetSpace(ctx, spaceID, gwc)
	if err == nil {
		c.spaces[spaceID] = space
	}
	return space, err
}

func (c *Converter) getResource(ctx context.Context, resourceID *storageprovider.ResourceId) (*storageprovider.ResourceInfo, error) {
	if r, ok := c.resources[resourceID.GetOpaqueId()]; ok {
		return r, nil
	}
	gwc, err := c.gatewaySelector.Next()
	if err != nil {
		return nil, err
	}
	resource, err := utils.GetResourceByID(ctx, resourceID, gwc)
	if err == nil {
		c.resources[resourceID.GetOpaqueId()] = resource
	}
	return resource, err
}

func (c *Converter) getUser(ctx context.Context, userID *user.UserId) (*user.User, error) {
	if u, ok := c.users[userID.GetOpaqueId()]; ok {
		return u, nil
	}
	gwc, err := c.gatewaySelector.Next()
	if err != nil {
		return nil, err
	}
	usr, err := utils.GetUserNoGroups(ctx, userID, gwc)
	if err == nil {
		c.users[userID.GetOpaqueId()] = usr
	}
	return usr, err
}

func composeMessage(nt NotificationTemplate, locale, defaultLocale, path string, vars map[string]any) (string, string, string, string, error) {
	subjectraw, messageraw := loadTemplates(nt, locale, defaultLocale, path)

	subject, err := executeTemplate(subjectraw, vars)
	if err != nil {
		return "", "", "", "", err
	}

	message, err := executeTemplate(messageraw, vars)
	return subject, subjectraw, message, messageraw, err
}

func loadTemplates(nt NotificationTemplate, locale, defaultLocale, path string) (string, string) {
	t := l10n.NewTranslatorFromCommonConfig(defaultLocale, _domain, path, _translationFS, "l10n/locale").Locale(locale)
	return t.Get(nt.Subject, []any{}...), t.Get(nt.Message, []any{}...)
}

func executeTemplate(raw string, vars map[string]any) (string, error) {
	for o, n := range _placeholders {
		raw = strings.ReplaceAll(raw, o, n)
	}
	tpl, err := template.New("").Parse(raw)
	if err != nil {
		return "", err
	}
	var writer bytes.Buffer
	if err := tpl.Execute(&writer, vars); err != nil {
		return "", err
	}

	return writer.String(), nil
}

func generateDetails(user *user.User, space *storageprovider.StorageSpace, item *storageprovider.ResourceInfo, shareid *collaboration.ShareId) map[string]any {
	details := make(map[string]any)

	if user != nil {
		details["user"] = map[string]string{
			"id":          user.GetId().GetOpaqueId(),
			"name":        user.GetUsername(),
			"displayname": user.GetDisplayName(),
		}
	}

	if space != nil {
		details["space"] = map[string]string{
			"id":   space.GetId().GetOpaqueId(),
			"name": space.GetName(),
		}
	}

	if item != nil {
		details["resource"] = map[string]string{
			"id":   storagespace.FormatResourceID(item.GetId()),
			"name": item.GetName(),
		}
	}

	if shareid != nil {
		details["share"] = map[string]string{
			"id": shareid.GetOpaqueId(),
		}
	}

	return details
}
