package connector_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"time"

	appproviderv1beta1 "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	providerv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	typesv1beta1 "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"

	"github.com/opencloud-eu/opencloud/pkg/shared"
	collabmocks "github.com/opencloud-eu/opencloud/services/collaboration/mocks"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/config"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/connector"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/helpers"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/middleware"
	"github.com/opencloud-eu/opencloud/services/graph/mocks"
)

var _ = Describe("LinkAccess", func() {
	const (
		// persistent links are openCloud resource ids
		source       = "storageid$spaceid!source"      // readable presentation
		gone         = "storageid$spaceid!gone"        // deleted
		secret       = "storageid$spaceid!secret"      // no permission
		secureView   = "storageid$spaceid!secure-view" // no download permission
		openDocument = "storageid$spaceid!open"        // the presentation that is open
		folder       = "storageid$spaceid!folder"      // a folder
		// the open presentation under its share jail id
		openShared = "a0ca6a90-a365-4782-871e-d44447bbc668$a0ca6a90-a365-4782-871e-d44447bbc668!open-share"
	)

	var (
		fc              *connector.FileConnector
		gatewayClient   *cs3mocks.GatewayAPIClient
		gatewaySelector *mocks.Selectable[gateway.GatewayAPIClient]
		cfg             *config.Config
		ctx             context.Context
	)

	// statReturns makes Stat of one resource id answer with the given response.
	statReturns := func(link string, res *providerv1beta1.StatResponse) {
		gatewayClient.On("Stat", mock.Anything, mock.MatchedBy(func(req *providerv1beta1.StatRequest) bool {
			return req.GetRef().GetResourceId().GetOpaqueId() == strings.SplitN(link, "!", 2)[1]
		})).Return(res, nil)
	}
	// aFile is the stat result of a readable presentation.
	aFile := func(opaqueID, name string, mtime uint64, canDownload bool) *providerv1beta1.StatResponse {
		return &providerv1beta1.StatResponse{
			Status: status.NewOK(context.Background()),
			Info: &providerv1beta1.ResourceInfo{
				Type:          providerv1beta1.ResourceType_RESOURCE_TYPE_FILE,
				Id:            &providerv1beta1.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: opaqueID},
				Path:          "/path/to/" + name,
				Mtime:         &typesv1beta1.Timestamp{Seconds: mtime, Nanos: 123456789},
				PermissionSet: &providerv1beta1.ResourcePermissions{Stat: true, InitiateFileDownload: canDownload},
			},
		}
	}
	// decodeToken returns the WopiContext inside a minted WOPI access token.
	decodeToken := func(token string) middleware.WopiContext {
		claims := &middleware.Claims{}
		_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) {
			return []byte(cfg.Wopi.Secret), nil
		})
		Expect(err).ToNot(HaveOccurred())
		return claims.WopiContext
	}

	BeforeEach(func() {
		cfg = &config.Config{
			Commons: &shared.Commons{OpenCloudURL: "https://cloud.opencloud.test"},
			App:     config.App{Name: "Collabora", Product: "Collabora"},
			Wopi: config.Wopi{
				WopiSrc: "https://wopi.opencloud.test",
				Secret:  "topsecret",
			},
			TokenManager: &config.TokenManager{JWTSecret: "secret"},
		}
		gatewayClient = cs3mocks.NewGatewayAPIClient(GinkgoT())
		gatewaySelector = mocks.NewSelectable[gateway.GatewayAPIClient](GinkgoT())
		gatewaySelector.On("Next").Return(gatewayClient, nil)
		fc = connector.NewFileConnector(gatewaySelector, cfg, nil, nil)

		// reva token of the user who has the presentation open
		now := time.Now()
		revaToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"aud": "reva", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(), "sub": "alice",
		}).SignedString([]byte(cfg.TokenManager.JWTSecret))
		Expect(err).ToNot(HaveOccurred())

		ctx = middleware.WopiContextToCtx(context.Background(), middleware.WopiContext{
			AccessToken: revaToken,
			FileReference: &providerv1beta1.Reference{
				ResourceId: &providerv1beta1.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "open"},
			},
			ViewMode: appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE,
		})
		ctx = ctxpkg.ContextSetUser(ctx, &userv1beta1.User{Username: "alice"})
	})

	linksOf := func(resp *connector.ConnectorResponse) []connector.LinkAccessEntry {
		Expect(resp.Status).To(Equal(200))
		return resp.Body.(connector.LinkAccessResponse).Links
	}

	It("200: resolves a readable file to WOPISrc, a read-only token, name and current mtime", func() {
		statReturns(source, aFile("source", "source.odp", 1790000000, true))

		resp, err := fc.LinkAccess(ctx, []string{source})
		Expect(err).ToNot(HaveOccurred())

		links := linksOf(resp)
		Expect(links).To(HaveLen(1))
		entry := links[0]
		Expect(entry.PersistentLink).To(Equal(source))
		Expect(entry.Status).To(BeZero(), "200 is the default and is omitted")
		Expect(entry.BaseFileName).To(Equal("source.odp"))
		Expect(entry.LastModifiedTime).To(Equal("2026-09-21T14:13:20.0000000Z"), "whole seconds, like WebDAV's mtime")

		linkedID := &providerv1beta1.ResourceId{StorageId: "storageid", SpaceId: "spaceid", OpaqueId: "source"}
		Expect(entry.WOPISrc).To(Equal("https://wopi.opencloud.test/wopi/files/" + helpers.HashResourceId(linkedID)))

		// the token is scoped to the linked file, read-only, for the same user
		token := decodeToken(entry.AccessToken)
		Expect(token.FileReference.GetResourceId().GetOpaqueId()).To(Equal("source"))
		Expect(token.FileReference.GetPath()).To(Equal("."), "same reference shape as OpenInApp, or GetFile fails")
		Expect(token.ViewMode).To(Equal(appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY))
		Expect(token.ViewOnlyToken).To(BeEmpty())
		Expect(token.TemplateReference).To(BeNil())
	})

	It("404: the file is gone", func() {
		statReturns(gone, &providerv1beta1.StatResponse{Status: status.NewNotFound(ctx, "gone")})

		links := linksOf(must(fc.LinkAccess(ctx, []string{gone})))
		Expect(links).To(Equal([]connector.LinkAccessEntry{{PersistentLink: gone, Status: 404}}))
	})

	It("404: a persistent link that is no openCloud resource id, without asking the storage", func() {
		links := linksOf(must(fc.LinkAccess(ctx, []string{"not-a-resource-id"})))
		Expect(links).To(Equal([]connector.LinkAccessEntry{{PersistentLink: "not-a-resource-id", Status: 404}}))
	})

	It("404: never answers with the open document itself", func() {
		statReturns(openDocument, aFile("open", "presentation.odp", 1790000000, true))

		links := linksOf(must(fc.LinkAccess(ctx, []string{openDocument})))
		Expect(links).To(Equal([]connector.LinkAccessEntry{{PersistentLink: openDocument, Status: 404}}))
	})

	It("404: never answers with the open document under another id", func() {
		statReturns(openShared, aFile("open", "presentation.odp", 1790000000, true))

		links := linksOf(must(fc.LinkAccess(ctx, []string{openShared})))
		Expect(links).To(Equal([]connector.LinkAccessEntry{{PersistentLink: openShared, Status: 404}}))
	})

	It("404: the persistent link names a folder", func() {
		res := aFile("folder", "Slides", 1790000000, true)
		res.Info.Type = providerv1beta1.ResourceType_RESOURCE_TYPE_CONTAINER
		statReturns(folder, res)

		links := linksOf(must(fc.LinkAccess(ctx, []string{folder})))
		Expect(links).To(Equal([]connector.LinkAccessEntry{{PersistentLink: folder, Status: 404}}))
	})

	It("500: the stat fails", func() {
		gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(nil, errors.New("gateway down"))

		links := linksOf(must(fc.LinkAccess(ctx, []string{source})))
		Expect(links).To(Equal([]connector.LinkAccessEntry{{PersistentLink: source, Status: 500}}))
	})

	It("500: the stat answers with an unexpected status", func() {
		statReturns(source, &providerv1beta1.StatResponse{Status: status.NewInternal(ctx, "broken")})

		links := linksOf(must(fc.LinkAccess(ctx, []string{source})))
		Expect(links).To(Equal([]connector.LinkAccessEntry{{PersistentLink: source, Status: 500}}))
	})

	It("403: the user may not read the file", func() {
		statReturns(secret, &providerv1beta1.StatResponse{Status: status.NewPermissionDenied(ctx, nil, "nope")})

		links := linksOf(must(fc.LinkAccess(ctx, []string{secret})))
		Expect(links).To(Equal([]connector.LinkAccessEntry{{PersistentLink: secret, Status: 403}}))
	})

	It("403: the user may see but not download the file (secure view)", func() {
		statReturns(secureView, aFile("secure-view", "secure.odp", 1790000000, false))

		links := linksOf(must(fc.LinkAccess(ctx, []string{secureView})))
		Expect(links).To(Equal([]connector.LinkAccessEntry{{PersistentLink: secureView, Status: 403}}))
	})

	It("multiple links: one entry per source, in request order", func() {
		statReturns(source, aFile("source", "source.odp", 1790000000, true))
		statReturns(gone, &providerv1beta1.StatResponse{Status: status.NewNotFound(ctx, "gone")})
		statReturns(secret, &providerv1beta1.StatResponse{Status: status.NewPermissionDenied(ctx, nil, "nope")})

		links := linksOf(must(fc.LinkAccess(ctx, []string{source, gone, secret, "DEFAULTS"})))
		Expect(links).To(HaveLen(3))
		Expect(links[0].PersistentLink).To(Equal(source))
		Expect(links[0].AccessToken).ToNot(BeEmpty())
		Expect(links[1]).To(Equal(connector.LinkAccessEntry{PersistentLink: gone, Status: 404}))
		Expect(links[2]).To(Equal(connector.LinkAccessEntry{PersistentLink: secret, Status: 403}))
	})

	It("resolves each link once and at most 100 links, the others get 413", func() {
		gatewayClient.On("Stat", mock.Anything, mock.Anything).Return(
			&providerv1beta1.StatResponse{Status: status.NewNotFound(ctx, "gone")}, nil)

		asked := []string{}
		for i := range 102 {
			asked = append(asked, fmt.Sprintf("storageid$spaceid!file-%d", i))
		}
		asked = append(asked, asked[0], asked[1]) // duplicates

		links := linksOf(must(fc.LinkAccess(ctx, asked)))
		Expect(links).To(HaveLen(102))
		Expect(links[99]).To(Equal(connector.LinkAccessEntry{PersistentLink: asked[99], Status: 404}))
		Expect(links[100]).To(Equal(connector.LinkAccessEntry{PersistentLink: asked[100], Status: 413}))
		Expect(links[101]).To(Equal(connector.LinkAccessEntry{PersistentLink: asked[101], Status: 413}))
		gatewayClient.AssertNumberOfCalls(GinkgoT(), "Stat", 100)
	})

	It("403: refuses views that cannot change the document, without asking the storage", func() {
		wopiContext, err := middleware.WopiContextFromCtx(ctx)
		Expect(err).ToNot(HaveOccurred())
		wopiContext.ViewMode = appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY
		readOnlyCtx := middleware.WopiContextToCtx(ctx, wopiContext)
		gatewaySelector.EXPECT().Next().Unset()

		resp, err := fc.LinkAccess(readOnlyCtx, []string{source})
		Expect(err).ToNot(HaveOccurred())
		Expect(resp.Status).To(Equal(403))
		gatewayClient.AssertNotCalled(GinkgoT(), "Stat", mock.Anything, mock.Anything)
	})

	It("DEFAULTS alone (a document without links being opened): empty Links, no storage call", func() {
		links := linksOf(must(fc.LinkAccess(ctx, []string{"DEFAULTS"})))
		Expect(links).To(BeEmpty())
		gatewayClient.AssertNotCalled(GinkgoT(), "Stat", mock.Anything, mock.Anything)
	})

	It("fails without a WOPI context", func() {
		gatewaySelector.EXPECT().Next().Unset()
		_, err := fc.LinkAccess(context.Background(), []string{source})
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("LinkAccess HTTP adapter", func() {
	var (
		fc          *collabmocks.FileConnectorService
		httpAdapter *connector.HttpAdapter
	)

	BeforeEach(func() {
		fc = &collabmocks.FileConnectorService{}
		con := &collabmocks.ConnectorService{}
		con.On("GetFileConnector").Return(fc)
		httpAdapter = connector.NewHttpAdapterWithConnector(con, &collabmocks.LockParser{})
	})

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/wopi/files/abc/linkaccess?access_token=x", strings.NewReader(body))
		w := httptest.NewRecorder()
		httpAdapter.LinkAccess(w, req)
		return w
	}

	It("passes PersistentLinks to the connector and writes the Links JSON", func() {
		fc.On("LinkAccess", mock.Anything, []string{"a", "DEFAULTS"}).Return(
			connector.NewResponseSuccessBody(connector.LinkAccessResponse{Links: []connector.LinkAccessEntry{{PersistentLink: "a", Status: 404}}}), nil)

		w := post(`{"PersistentLink":"a","PersistentLinks":["a","DEFAULTS"]}`)
		Expect(w.Code).To(Equal(200))
		Expect(w.Header().Get("Content-Type")).To(Equal("application/json"))
		var got map[string]any
		Expect(json.Unmarshal(w.Body.Bytes(), &got)).To(Succeed())
		Expect(got).To(Equal(map[string]any{"Links": []any{map[string]any{"PersistentLink": "a", "Status": float64(404)}}}))
	})

	It("400 on a malformed body", func() {
		Expect(post(`{not json`).Code).To(Equal(400))
		fc.AssertNotCalled(GinkgoT(), "LinkAccess", mock.Anything, mock.Anything)
	})

	It("500 when the connector fails", func() {
		fc.On("LinkAccess", mock.Anything, mock.Anything).Return(nil, errors.New("boom"))
		Expect(post(`{"PersistentLinks":["a"]}`).Code).To(Equal(500))
	})
})

// must unwraps a (response, error) pair in tests.
func must(resp *connector.ConnectorResponse, err error) *connector.ConnectorResponse {
	Expect(err).ToNot(HaveOccurred())
	return resp
}
