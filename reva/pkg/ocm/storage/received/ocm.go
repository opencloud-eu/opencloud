// Copyright 2018-2023 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package ocm

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/xml"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	ocmpb "github.com/cs3org/go-cs3apis/cs3/sharing/ocm/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typepb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/rs/zerolog"
	"github.com/studio-b12/gowebdav"

	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/events"
	"github.com/opencloud-eu/opencloud/reva/pkg/mime"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/todo/pool"
	"github.com/opencloud-eu/opencloud/reva/pkg/rhttp/router"
	"github.com/opencloud-eu/opencloud/reva/pkg/sharedconf"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/registry"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils/cfg"
)

func init() {
	registry.Register("ocmreceived", New)
}

type driver struct {
	c       *config
	gateway *pool.Selector[gateway.GatewayAPIClient]
	basic   sync.Map // addresses that take the secret of a share only as Basic
	tokens  *exchanger
}

type config struct {
	GatewaySVC           string `mapstructure:"gatewaysvc"`
	Insecure             bool   `mapstructure:"insecure"`
	StorageRoot          string `mapstructure:"storage_root"`
	ServiceAccountID     string `mapstructure:"service_account_id"`
	ServiceAccountSecret string `mapstructure:"service_account_secret"`

	SigningKey          string              `mapstructure:"signing_key"            docs:";Path of the Ed25519 private key (PKCS#8 PEM) that signs token requests. Empty turns the token exchange off."`
	ProviderDomain      string              `mapstructure:"provider_domain"        docs:";The same domain registered in the provider authorizer. Token requests name it."`
	HTTPSigPrivatePeers map[string][]string `mapstructure:"http_sig_private_peers" docs:";Private <ip>:<port> addresses that a server may be asked for tokens at, by the host of the server."`
}

func (c *config) ApplyDefaults() {
	c.GatewaySVC = sharedconf.GetGatewaySVC(c.GatewaySVC)
}

// BearerAuthenticator represents an authenticator that adds a Bearer token to the Authorization header of HTTP requests.
type BearerAuthenticator struct {
	Token   string
	refused func()
}

// Authorize adds the Bearer token to the Authorization header of the provided HTTP request.
func (b BearerAuthenticator) Authorize(_ *http.Client, r *http.Request, _ string) error {
	r.Header.Add("Authorization", "Bearer "+b.Token)
	return nil
}

// Verify never asks to send the request again. It only reports a refused token.
func (b BearerAuthenticator) Verify(_ *http.Client, r *http.Response, _ string) (bool, error) {
	if r.StatusCode == http.StatusUnauthorized && b.refused != nil {
		b.refused()
	}
	return false, nil
}

// Clone creates a new instance of the BearerAuthenticator.
func (b BearerAuthenticator) Clone() gowebdav.Authenticator {
	return b
}

// Close is not implemented for the BearerAuthenticator. It always returns nil.
func (BearerAuthenticator) Close() error {
	return nil
}

// secretAuthenticator logs in with the secret of a share, as a Bearer token first. Nextcloud
// takes it only as the user name of Basic, so a refused request is sent once more that way.
type secretAuthenticator struct {
	secret    string
	basic     bool
	tookBasic func() // called when the server took the secret as Basic
}

// Authorize adds the secret to the Authorization header of the provided HTTP request.
func (a *secretAuthenticator) Authorize(_ *http.Client, r *http.Request, _ string) error {
	if r.Body == nil {
		// gowebdav calls it to send the request again, also without a body
		r.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
	}
	if a.basic {
		r.SetBasicAuth(a.secret, "")
	} else {
		r.Header.Set("Authorization", "Bearer "+a.secret)
	}
	return nil
}

// Verify asks gowebdav to send a refused Bearer request again as Basic.
func (a *secretAuthenticator) Verify(_ *http.Client, rs *http.Response, _ string) (bool, error) {
	if a.basic {
		if rs.StatusCode < http.StatusMultipleChoices {
			a.tookBasic()
		}
		return false, nil
	}
	a.basic = rs.StatusCode == http.StatusUnauthorized
	return a.basic, nil
}

// Clone creates a copy for one request, Verify changes it.
func (a *secretAuthenticator) Clone() gowebdav.Authenticator {
	c := *a
	return &c
}

// Close is not implemented for the secretAuthenticator. It always returns nil.
func (*secretAuthenticator) Close() error {
	return nil
}

// New creates an OCM storage driver.
func New(m map[string]interface{}, _ events.Stream, _ *zerolog.Logger) (storage.FS, error) {
	var c config
	if err := cfg.Decode(m, &c); err != nil {
		return nil, err
	}

	gateway, err := pool.GatewaySelector(c.GatewaySVC)
	if err != nil {
		return nil, err
	}

	tokens, err := newExchanger(&c)
	if err != nil {
		return nil, err
	}

	d := &driver{
		c:       &c,
		gateway: gateway,
		tokens:  tokens,
	}

	return d, nil
}

func shareInfoFromPath(path string) (*ocmpb.ShareId, string) {
	// the path is of the type /share_id[/rel_path]
	shareID, rel := router.ShiftPath(path)
	return &ocmpb.ShareId{OpaqueId: shareID}, rel
}

func shareInfoFromReference(ref *provider.Reference) (*ocmpb.ShareId, string) {
	if ref.ResourceId == nil {
		return shareInfoFromPath(ref.Path)
	}

	if ref.ResourceId.SpaceId == ref.ResourceId.OpaqueId {
		return &ocmpb.ShareId{OpaqueId: ref.ResourceId.SpaceId}, ref.Path
	}
	decodedBytes, err := base64.StdEncoding.DecodeString(ref.ResourceId.OpaqueId)
	if err != nil {
		// this should never happen
		return &ocmpb.ShareId{OpaqueId: ref.ResourceId.SpaceId}, ref.Path
	}
	return &ocmpb.ShareId{OpaqueId: ref.ResourceId.SpaceId}, filepath.Join(string(decodedBytes), ref.Path)

}

// pathInShare returns rel as a path below the address of the share. The address of a file share is
// the file itself, so only its root and its name exist there.
func pathInShare(share *ocmpb.ReceivedShare, rel string) (string, error) {
	if share.ResourceType != provider.ResourceType_RESOURCE_TYPE_FILE { //nolint:staticcheck // we will update our ocm implementation later
		return rel, nil
	}
	if p := filepath.Join("/", rel); p != "/" && p != filepath.Join("/", share.Name) {
		return "", errtypes.NotFound(rel)
	}
	return "/", nil
}

func (d *driver) getWebDAVFromShare(ctx context.Context, forUser *userpb.UserId, shareID *ocmpb.ShareId) (*ocmpb.ReceivedShare, *ocmpb.WebDAVProtocol, error) {
	// TODO: we may want to cache the share
	req := &ocmpb.GetReceivedOCMShareRequest{
		Ref: &ocmpb.ShareReference{
			Spec: &ocmpb.ShareReference_Id{
				Id: shareID,
			},
		},
	}
	if forUser != nil {
		req.Opaque = utils.AppendJSONToOpaque(nil, "userid", forUser)
	}
	gwc, err := d.gateway.Next()
	if err != nil {
		return nil, nil, err
	}
	res, err := gwc.GetReceivedOCMShare(ctx, req)
	if err != nil {
		return nil, nil, err
	}

	if res.Status.Code != rpc.Code_CODE_OK {
		if res.Status.Code == rpc.Code_CODE_NOT_FOUND {
			return nil, nil, errtypes.NotFound("share not found")
		}
		return nil, nil, errtypes.InternalError(res.Status.Message)
	}

	dav, ok := getWebDAVProtocol(res.Share.Protocols)
	if !ok {
		return nil, nil, errtypes.NotFound("share does not contain a WebDAV endpoint")
	}

	return res.Share, dav, nil
}

func getWebDAVProtocol(protocols []*ocmpb.Protocol) (*ocmpb.WebDAVProtocol, bool) {
	for _, p := range protocols {
		if dav, ok := p.Term.(*ocmpb.Protocol_WebdavOptions); ok {
			return dav.WebdavOptions, true
		}
	}
	return nil, false
}

func (d *driver) webdavClient(ctx context.Context, forUser *userpb.UserId, ref *provider.Reference) (*gowebdav.Client, *ocmpb.ReceivedShare, string, error) {
	id, rel := shareInfoFromReference(ref)

	share, dav, err := d.getWebDAVFromShare(ctx, forUser, id)
	if err != nil {
		return nil, nil, "", err
	}

	rel, err = pathInShare(share, rel)
	if err != nil {
		return nil, nil, "", err
	}

	endpoint, err := url.PathUnescape(dav.GetUri())
	if err != nil {
		return nil, nil, "", err
	}

	_, basic := d.basic.Load(endpoint)
	auth, err := d.tokens.authenticator(ctx, share.GetCreator().GetIdp(), dav, &secretAuthenticator{
		secret:    dav.GetSharedSecret(),
		basic:     basic,
		tookBasic: func() { d.basic.Store(endpoint, true) },
	})
	if err != nil {
		return nil, nil, "", err
	}
	c := gowebdav.NewAuthClient(endpoint, gowebdav.NewPreemptiveAuth(auth))
	if d.c.Insecure {
		c.SetTransport(&http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		})
	}

	return c, share, rel, nil
}

// ownerRefusal keeps a refusal of the owner's instance, the raw WebDAV error would
// become an internal error. CERNBox answers 401 when it doesn't take the secret any more.
func ownerRefusal(err error) error {
	if gowebdav.IsErrCode(err, http.StatusForbidden) || gowebdav.IsErrCode(err, http.StatusUnauthorized) {
		return errtypes.PermissionDenied(err.Error())
	}
	return err
}

func (d *driver) CreateDir(ctx context.Context, ref *provider.Reference) (*storage.CreateDirResult, error) {
	client, _, rel, err := d.webdavClient(ctx, nil, ref)
	if err != nil {
		return nil, err
	}
	if err := client.MkdirAll(rel, 0); err != nil {
		return nil, ownerRefusal(err)
	}
	return &storage.CreateDirResult{}, nil
}

func (d *driver) Delete(ctx context.Context, ref *provider.Reference) (*storage.DeleteResult, error) {
	client, _, rel, err := d.serviceWebdavClient(ctx, ref)
	if err != nil {
		return nil, err
	}
	if err := client.RemoveAll(rel); err != nil {
		return nil, ownerRefusal(err)
	}
	return &storage.DeleteResult{}, nil
}

func (d *driver) TouchFile(ctx context.Context, ref *provider.Reference, markprocessing bool, mtime string) (*storage.TouchFileResult, error) {
	client, share, rel, err := d.serviceWebdavClient(ctx, ref)
	if err != nil {
		return nil, err
	}
	if err := client.Write(rel, []byte{}, 0); err != nil {
		return nil, ownerRefusal(err)
	}
	// report the node like a stat would, so the upload coordinator does not have to stat
	// the new file on the remote instance
	return &storage.TouchFileResult{
		SpaceOwner: share.GetCreator(),
		SpaceID:    share.GetId().GetOpaqueId(),
		ResourceID: resourceID(share, rel),
	}, nil
}

func (d *driver) Move(ctx context.Context, oldRef, newRef *provider.Reference) (*storage.MoveResult, error) {
	client, share, relOld, err := d.webdavClient(ctx, nil, oldRef)
	if err != nil {
		return nil, err
	}
	_, relNew := shareInfoFromReference(newRef)
	relNew, err = pathInShare(share, relNew)
	if err != nil {
		return nil, err
	}

	return nil, ownerRefusal(client.Rename(relOld, relNew, false))
}

func getPathFromShareIDAndRelPath(shareID *ocmpb.ShareId, relPath string) string {
	return filepath.Join("/", shareID.OpaqueId, relPath)
}

// resourceID returns the id of the resource at path p, relative to the root of the received
// share. Ids are of the format <ocmstorageproviderid>$<shareid>!<base64 of the relative path>.
// A file share is opened at its root, its id keeps its name.
func resourceID(share *ocmpb.ReceivedShare, p string) *provider.ResourceId {
	if share.ResourceType == provider.ResourceType_RESOURCE_TYPE_FILE { //nolint:staticcheck // we will update our ocm implementation later
		p = share.Name
	}
	return &provider.ResourceId{
		StorageId: utils.OCMStorageProviderID,
		SpaceId:   share.GetId().GetOpaqueId(),
		OpaqueId:  base64.StdEncoding.EncodeToString([]byte(filepath.Join("/", p))),
	}
}

// convertStatToResourceInfo converts the webdav file info of the resource at path p, relative
// to the root of the received share. We cannot take the path from the file info: for a stat
// gowebdav only keeps the base name, so "/a/b.txt" would come back as "/b.txt".
func convertStatToResourceInfo(f fs.FileInfo, share *ocmpb.ReceivedShare, p string) (*provider.ResourceInfo, error) {
	p = filepath.Join("/", p)
	t := provider.ResourceType_RESOURCE_TYPE_FILE
	if f.IsDir() {
		t = provider.ResourceType_RESOURCE_TYPE_CONTAINER
	}

	webdavFile, ok := f.(gowebdav.File)
	if !ok {
		return nil, errtypes.InternalError("could not get webdav props")
	}

	var name string
	switch {
	case share.ResourceType == provider.ResourceType_RESOURCE_TYPE_FILE: //nolint:staticcheck // we will update our ocm implementation later
		name = share.Name
	case p == "/":
		name = share.Name
	default:
		name = webdavFile.Name()
	}

	id := resourceID(share, p)
	webdavProtocol, _ := getWebDAVProtocol(share.Protocols)

	ri := provider.ResourceInfo{
		Type:     t,
		Id:       id,
		MimeType: mime.Detect(f.IsDir(), name),
		Path:     name,
		Name:     name,
		Size:     uint64(f.Size()),
		Mtime: &typepb.Timestamp{
			Seconds: uint64(f.ModTime().Unix()),
		},
		Etag:          webdavFile.ETag(),
		Owner:         share.Creator,
		PermissionSet: webdavProtocol.Permissions.Permissions,
	}

	if t == provider.ResourceType_RESOURCE_TYPE_FILE {
		// get SHA1 checksum from OpenCloud specific properties if available
		propstat := webdavFile.Sys().(gowebdav.Props)
		ri.Checksum = extractChecksum(propstat)
	}

	if f.(gowebdav.File).StatusCode() == 425 {
		ri.Opaque = utils.AppendPlainToOpaque(ri.Opaque, "status", "processing")
	}

	return &ri, nil
}

func extractChecksum(props gowebdav.Props) *provider.ResourceChecksum {
	checksums := props.GetString(xml.Name{Space: "http://owncloud.org/ns", Local: "checksums"})
	if checksums == "" {
		return &provider.ResourceChecksum{
			Type: provider.ResourceChecksumType_RESOURCE_CHECKSUM_TYPE_INVALID,
		}
	}
	re := regexp.MustCompile("SHA1:(.*)")
	matches := re.FindStringSubmatch(checksums)
	if len(matches) == 2 {
		return &provider.ResourceChecksum{
			Type: provider.ResourceChecksumType_RESOURCE_CHECKSUM_TYPE_SHA1,
			Sum:  matches[1],
		}
	}
	return &provider.ResourceChecksum{
		Type: provider.ResourceChecksumType_RESOURCE_CHECKSUM_TYPE_INVALID,
	}
}

func (d *driver) GetMD(ctx context.Context, ref *provider.Reference, _ []string, _ []string) (*provider.ResourceInfo, error) {
	var (
		client *gowebdav.Client
		share  *ocmpb.ReceivedShare
		rel    string
		err    error
	)
	if token, ok := ctxpkg.ContextGetToken(ctx); ok && token != "" {
		client, share, rel, err = d.webdavClient(ctx, nil, ref)
	} else {
		// the upload coordinator stats an upload it finishes with the context of the
		// upload's executant, whose request, and with it the token, is gone by then
		client, share, rel, err = d.serviceWebdavClient(ctx, ref)
	}
	if err != nil {
		return nil, err
	}

	info, err := client.StatWithProps(rel, []string{}) // request all properties by giving an empty list
	if err != nil {
		if gowebdav.IsErrNotFound(err) {
			return nil, errtypes.NotFound(ref.GetPath())
		}
		return nil, ownerRefusal(err)
	}

	return convertStatToResourceInfo(info, share, rel)
}

func (d *driver) ListFolder(ctx context.Context, ref *provider.Reference, _ []string, _ []string) ([]*provider.ResourceInfo, error) {
	client, share, rel, err := d.webdavClient(ctx, nil, ref)
	if err != nil {
		return nil, err
	}

	list, err := client.ReadDirWithProps(rel, []string{}) // request all properties by giving an empty list
	if err != nil {
		return nil, ownerRefusal(err)
	}

	res := make([]*provider.ResourceInfo, 0, len(list))
	for _, r := range list {
		info, err := convertStatToResourceInfo(r, share, filepath.Join(rel, r.Name()))
		if err != nil {
			return nil, err
		}
		res = append(res, info)
	}
	return res, nil
}

func (d *driver) Download(ctx context.Context, ref *provider.Reference, openReaderfunc func(*provider.ResourceInfo) bool) (*provider.ResourceInfo, io.ReadCloser, error) {
	client, share, rel, err := d.webdavClient(ctx, nil, ref)
	if err != nil {
		return nil, nil, err
	}

	info, err := client.StatWithProps(rel, []string{}) // request all properties by giving an empty list
	if err != nil {
		if gowebdav.IsErrNotFound(err) {
			return nil, nil, errtypes.NotFound(ref.GetPath())
		}
		return nil, nil, ownerRefusal(err)
	}
	md, err := convertStatToResourceInfo(info, share, rel)
	if err != nil {
		return nil, nil, err
	}

	if !openReaderfunc(md) {
		return md, nil, nil
	}

	reader, err := client.ReadStream(rel)
	return md, reader, ownerRefusal(err)
}

func (d *driver) GetPathByID(ctx context.Context, id *provider.ResourceId) (string, error) {
	shareID, rel := shareInfoFromReference(&provider.Reference{
		ResourceId: id,
	})
	return getPathFromShareIDAndRelPath(shareID, rel), nil
}

func (d *driver) Shutdown(ctx context.Context) error {
	return nil
}

func (d *driver) CreateHome(ctx context.Context) error {
	return errtypes.NotSupported("operation not supported")
}

func (d *driver) GetHome(ctx context.Context) (string, error) {
	return "", errtypes.NotSupported("operation not supported")
}

func (d *driver) ListRevisions(ctx context.Context, ref *provider.Reference) ([]*provider.FileVersion, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) DownloadRevision(ctx context.Context, ref *provider.Reference, key string, openReaderFunc func(md *provider.ResourceInfo) bool) (*provider.ResourceInfo, io.ReadCloser, error) {
	return nil, nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) RestoreRevision(ctx context.Context, ref *provider.Reference, key string) (*storage.RestoreRevisionResult, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) ListRecycle(ctx context.Context, ref *provider.Reference, key, relativePath string) ([]*provider.RecycleItem, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) RestoreRecycleItem(ctx context.Context, ref *provider.Reference, key, relativePath string, restoreRef *provider.Reference) (*storage.RestoreRecycleItemResult, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) PurgeRecycleItem(ctx context.Context, ref *provider.Reference, key, relativePath string) error {
	return errtypes.NotSupported("operation not supported")
}

func (d *driver) EmptyRecycle(ctx context.Context, ref *provider.Reference) error {
	return errtypes.NotSupported("operation not supported")
}

func (d *driver) AddGrant(ctx context.Context, ref *provider.Reference, g *provider.Grant) error {
	return errtypes.NotSupported("operation not supported")
}

func (d *driver) DenyGrant(ctx context.Context, ref *provider.Reference, g *provider.Grantee) error {
	return errtypes.NotSupported("operation not supported")
}

func (d *driver) RemoveGrant(ctx context.Context, ref *provider.Reference, g *provider.Grant) error {
	return errtypes.NotSupported("operation not supported")
}

func (d *driver) UpdateGrant(ctx context.Context, ref *provider.Reference, g *provider.Grant) error {
	return errtypes.NotSupported("operation not supported")
}

func (d *driver) ListGrants(ctx context.Context, ref *provider.Reference) ([]*provider.Grant, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) GetQuota(ctx context.Context, ref *provider.Reference) ( /*TotalBytes*/ uint64 /*UsedBytes*/, uint64, uint64, error) {
	return 0, 0, 0, errtypes.NotSupported("operation not supported")
}

func (d *driver) CreateReference(ctx context.Context, path string, targetURI *url.URL) error {
	return errtypes.NotSupported("operation not supported")
}

func (d *driver) SetArbitraryMetadata(ctx context.Context, ref *provider.Reference, md *provider.ArbitraryMetadata) (*storage.MetadataResult, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) UnsetArbitraryMetadata(ctx context.Context, ref *provider.Reference, keys []string) (*storage.MetadataResult, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

// SetLock sets a lock on a file
func (d *driver) SetLock(ctx context.Context, ref *provider.Reference, lock *provider.Lock) (*storage.SetLockResult, error) {
	client, _, rel, err := d.webdavClient(ctx, nil, ref)
	if err != nil {
		return nil, err
	}

	if err := client.Lock(rel, lock.GetLockId()); err != nil {
		return nil, ownerRefusal(err)
	}
	return &storage.SetLockResult{}, nil
}

func (d *driver) GetLock(ctx context.Context, ref *provider.Reference) (*provider.Lock, error) {
	client, _, rel, err := d.webdavClient(ctx, nil, ref)
	if err != nil {
		return nil, err
	}

	// client.GetLock is no use here: its PROPFIND doesn't ask for
	// lockdiscovery. We ask for getetag as well because a server without a
	// lock answers lockdiscovery with a 404 propstat, and gowebdav fails the
	// stat when the 200 propstat is missing.
	info, err := client.StatWithProps(rel, []string{"lockdiscovery", "getetag"})
	if err != nil {
		return nil, ownerRefusal(err)
	}

	props, ok := info.Sys().(gowebdav.Props)
	if !ok {
		return nil, errtypes.InternalError("could not get webdav props")
	}

	lock := parseLockDiscovery(props)
	if lock == nil {
		return nil, errtypes.NotFound("no lock found")
	}
	return lock, nil
}

// parseLockDiscovery returns the active lock of a lockdiscovery property, or
// nil when the resource isn't locked. gowebdav keeps the inner XML of the
// property as a string, and renders a missing property as "<nil>".
func parseLockDiscovery(props gowebdav.Props) *provider.Lock {
	raw := props.GetString(xml.Name{Space: "DAV:", Local: "lockdiscovery"})

	// The tags carry the prefix of the server's response (d:, D:, ...),
	// which isn't bound in the inner XML, so the struct matches on the local
	// names only.
	var activeLock struct {
		LockScope struct {
			Exclusive *struct{} `xml:"exclusive"`
			Shared    *struct{} `xml:"shared"`
		} `xml:"lockscope"`
		LockToken struct {
			Href string `xml:"href"`
		} `xml:"locktoken"`
	}
	if err := xml.Unmarshal([]byte(raw), &activeLock); err != nil {
		return nil
	}
	token := strings.TrimSpace(activeLock.LockToken.Href)
	if token == "" {
		return nil
	}

	lockType := provider.LockType_LOCK_TYPE_EXCL
	if activeLock.LockScope.Shared != nil && activeLock.LockScope.Exclusive == nil {
		lockType = provider.LockType_LOCK_TYPE_SHARED
	}
	return &provider.Lock{LockId: token, Type: lockType}
}

func (d *driver) RefreshLock(ctx context.Context, ref *provider.Reference, lock *provider.Lock, existingLockID string) error {
	client, _, rel, err := d.webdavClient(ctx, nil, ref)
	if err != nil {
		return err
	}

	return ownerRefusal(client.RefreshLock(rel, lock.GetLockId()))
}

// Unlock removes a lock from a file
func (d *driver) Unlock(ctx context.Context, ref *provider.Reference, lock *provider.Lock) (*storage.UnlockResult, error) {
	client, _, rel, err := d.webdavClient(ctx, nil, ref)
	if err != nil {
		return nil, err
	}

	if err := client.Unlock(rel, lock.GetLockId()); err != nil {
		return nil, ownerRefusal(err)
	}
	return &storage.UnlockResult{}, nil
}

func (d *driver) ListStorageSpaces(ctx context.Context, filters []*provider.ListStorageSpacesRequest_Filter, _ bool) ([]*provider.StorageSpace, error) {
	spaceTypes := map[string]struct{}{}
	var exists = struct{}{}
	appendTypes := []string{}
	for _, f := range filters {
		if f.Type == provider.ListStorageSpacesRequest_Filter_TYPE_SPACE_TYPE {
			spaceType := f.GetSpaceType()
			if spaceType == "+mountpoint" {
				appendTypes = append(appendTypes, strings.TrimPrefix(spaceType, "+"))
				continue
			}
			spaceTypes[spaceType] = exists
		}
	}

	gwc, err := d.gateway.Next()
	if err != nil {
		return nil, err
	}
	lrsRes, err := gwc.ListReceivedOCMShares(ctx, &ocmpb.ListReceivedOCMSharesRequest{})
	if err != nil {
		return nil, err
	}
	// FIXME This might have to be ListOCMShares
	// these are grants

	lsRes, err := gwc.ListOCMShares(ctx, &ocmpb.ListOCMSharesRequest{})
	if err != nil {
		return nil, err
	}

	if len(spaceTypes) == 0 {
		spaceTypes["mountpoint"] = exists
	}
	for _, s := range appendTypes {
		spaceTypes[s] = exists
	}

	spaces := []*provider.StorageSpace{}
	for k := range spaceTypes {
		if k == "mountpoint" {
			for _, share := range lrsRes.Shares {
				root := &provider.ResourceId{
					StorageId: utils.OCMStorageProviderID,
					SpaceId:   share.Id.OpaqueId,
					OpaqueId:  share.Id.OpaqueId,
				}
				space := &provider.StorageSpace{
					Id: &provider.StorageSpaceId{
						OpaqueId: storagespace.FormatResourceID(root),
					},
					SpaceType: "mountpoint",
					Owner: &userpb.User{
						Id: share.Grantee.GetUserId(),
					},
					Root: root,
				}

				spaces = append(spaces, space)
			}
			for _, share := range lsRes.Shares {
				root := &provider.ResourceId{
					StorageId: utils.OCMStorageProviderID,
					SpaceId:   share.Id.OpaqueId,
					OpaqueId:  share.Id.OpaqueId,
				}
				space := &provider.StorageSpace{
					Id: &provider.StorageSpaceId{
						OpaqueId: storagespace.FormatResourceID(root),
					},
					SpaceType: "mountpoint",
					Owner: &userpb.User{
						Id: share.Grantee.GetUserId(),
					},
					Root: root,
				}

				spaces = append(spaces, space)
			}
		}
	}

	return spaces, nil
}

func (d *driver) CreateStorageSpace(ctx context.Context, req *provider.CreateStorageSpaceRequest) (*provider.CreateStorageSpaceResponse, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) UpdateStorageSpace(ctx context.Context, req *provider.UpdateStorageSpaceRequest) (*provider.UpdateStorageSpaceResponse, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) DeleteStorageSpace(ctx context.Context, req *provider.DeleteStorageSpaceRequest) (*storage.DeleteStorageSpaceResult, error) {
	return nil, errtypes.NotSupported("operation not supported")
}

func (d *driver) AddLabel(ctx context.Context, ref *provider.Reference, userID *userpb.UserId, label string) error {
	return errtypes.NotSupported("AddLabel not implemented")
}

func (d *driver) RemoveLabel(ctx context.Context, ref *provider.Reference, userID *userpb.UserId, label string) error {
	return errtypes.NotSupported("RemoveLabel not implemented")
}

func (d *driver) PrepareUpload(_ context.Context, _ *provider.Reference, _ string, info storage.UploadInfo) (*storage.PrepareUploadResult, error) {
	return &storage.PrepareUploadResult{VersionCreated: info.NodeExisted}, nil
}

func (d *driver) RollbackUpload(_ context.Context, _ *provider.Reference, _ string, _ storage.RollbackInfo) error {
	return nil
}
