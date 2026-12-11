package svc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"

	"github.com/opencloud-eu/reva/v3/pkg/rgrpc/status"
	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"
	cs3mocks "github.com/opencloud-eu/reva/v3/tests/cs3mocks/mocks"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/graph/mocks"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/config/defaults"
	identitymocks "github.com/opencloud-eu/opencloud/services/graph/pkg/identity/mocks"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/metrics"
	service "github.com/opencloud-eu/opencloud/services/graph/pkg/service/v0"
)

func testSchemaExtensions() *schemaextensions.Schema {
	GinkgoHelper()
	schema, err := schemaextensions.NewSchema([]schemaextensions.Definition{
		{
			ID:          "contoso_project",
			Description: "Project tracking",
			TargetTypes: []string{schemaextensions.TargetDriveItem},
			Properties: []schemaextensions.Property{
				{Name: "status", Type: "String", FullText: true},
				{Name: "priority", Type: "Integer"},
				{Name: "ratio", Type: "Double"},
				{Name: "done", Type: "Boolean"},
				{Name: "due", Type: "DateTime"},
				{Name: "labels", Type: "Collection(String)"},
				{Name: "sizes", Type: "Collection(Integer)"},
				{Name: "site", Type: "GeoCoordinates", Deprecated: true},
			},
		},
		{
			ID:          "acme_review",
			TargetTypes: []string{schemaextensions.TargetDriveItem},
			Status:      schemaextensions.StatusDeprecated,
			Properties:  []schemaextensions.Property{{Name: "state", Type: "String"}},
		},
	})
	Expect(err).NotTo(HaveOccurred())
	return schema
}

var _ = Describe("Schema extensions", func() {
	const namespace = "http://opencloud.eu/ns/extensions/"

	var (
		svc           service.Service
		gatewayClient *cs3mocks.GatewayAPIClient
		tape          *httptest.ResponseRecorder

		storageID, spaceID, itemID string
		stored                     map[string]string
		permissions                *provider.ResourcePermissions
	)

	answer := func() map[string]any {
		GinkgoHelper()
		var out map[string]any
		dec := json.NewDecoder(tape.Body)
		dec.UseNumber()
		Expect(dec.Decode(&out)).To(Succeed(), tape.Body.String())
		return out
	}

	BeforeEach(func() {
		storageID, spaceID, itemID = uuid.NewString(), uuid.NewString(), uuid.NewString()
		stored = map[string]string{
			namespace + "contoso_project/status":   "s:reviewed",
			namespace + "contoso_project/priority": "n:3",
			namespace + "contoso_project/due":      "d:2026-10-01T00:00:00Z",
			// no definition reads this one
			namespace + "contoso_project/owner": "s:alice",
			namespace + "acme_review/state":     "s:open",
			"tags":                              "a,b",
		}
		permissions = &provider.ResourcePermissions{Stat: true, InitiateFileUpload: true}

		gatewayClient = cs3mocks.NewGatewayAPIClient(GinkgoT())
		gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).RunAndReturn(func(context.Context, *provider.StatRequest, ...grpc.CallOption) (*provider.StatResponse, error) {
			return &provider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &provider.ResourceInfo{
					Type:              provider.ResourceType_RESOURCE_TYPE_FILE,
					Id:                &provider.ResourceId{StorageId: storageID, SpaceId: spaceID, OpaqueId: itemID},
					PermissionSet:     permissions,
					ArbitraryMetadata: &provider.ArbitraryMetadata{Metadata: stored},
				},
			}, nil
		}).Maybe()
		tape = httptest.NewRecorder()

		cfg := defaults.FullDefaultConfig()
		cfg.Identity.LDAP.CACert = ""
		cfg.TokenManager.JWTSecret = "loremipsum"
		cfg.Commons = &shared.Commons{}
		cfg.GRPCClientTLS = &shared.GRPCClientTLS{}

		logger := log.NewLogger()
		m, _ := metrics.New(prometheus.NewRegistry(), &logger, func([]string) (string, string) { return "", "" })
		gatewaySelector := mocks.NewSelectable[gateway.GatewayAPIClient](GinkgoT())
		gatewaySelector.EXPECT().Next().Return(gatewayClient, nil).Maybe()

		var err error
		svc, err = service.NewService(
			service.Config(cfg),
			service.Metrics(m),
			service.WithIdentityBackend(&identitymocks.Backend{}),
			service.WithGatewaySelector(gatewaySelector),
			service.WithSchemaExtensions(testSchemaExtensions()),
		)
		Expect(err).ToNot(HaveOccurred())
	})

	Describe("the definitions", func() {
		get := func(id string) *http.Request {
			r := httptest.NewRequest(http.MethodGet, "/graph/v1beta1/schemaExtensions/"+id, nil)
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("schemaExtensionID", id)
			return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		}

		It("lists them the way the configuration orders them", func() {
			svc.ListSchemaExtensions(tape, get(""))

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			value := answer()["value"].([]any)
			Expect(value).To(HaveLen(2))
			Expect(value[0]).To(Equal(map[string]any{
				"id":          "contoso_project",
				"description": "Project tracking",
				"targetTypes": []any{"driveItem"},
				"status":      "Available",
				"properties": []any{
					map[string]any{"name": "status", "type": "String", "@libre.graph.fullText": true},
					map[string]any{"name": "priority", "type": "Integer"},
					map[string]any{"name": "ratio", "type": "Double"},
					map[string]any{"name": "done", "type": "Boolean"},
					map[string]any{"name": "due", "type": "DateTime"},
					map[string]any{"name": "labels", "type": "Collection(String)"},
					map[string]any{"name": "sizes", "type": "Collection(Integer)"},
					map[string]any{"name": "site", "type": "GeoCoordinates", "@libre.graph.deprecated": true},
				},
			}))
			Expect(value[1].(map[string]any)["status"]).To(Equal("Deprecated"))
		})

		It("returns one by its id", func() {
			svc.GetSchemaExtension(tape, get("acme_review"))

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).To(Equal(map[string]any{
				"id":          "acme_review",
				"targetTypes": []any{"driveItem"},
				"status":      "Deprecated",
				"properties":  []any{map[string]any{"name": "state", "type": "String"}},
			}))
		})

		It("answers 404 for an id that is not defined", func() {
			svc.GetSchemaExtension(tape, get("contoso_other"))
			Expect(tape.Code).To(Equal(http.StatusNotFound))
		})
	})

	Describe("the data of a driveItem", func() {
		patch := func(body string) {
			r := httptest.NewRequest(http.MethodPatch, "/graph/v1beta1/drives/d/items/i", strings.NewReader(body))
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("driveID", storageID+"$"+spaceID)
			rctx.URLParams.Add("itemID", storageID+"$"+spaceID+"!"+itemID)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
			svc.UpdateDriveItem(func(http.ResponseWriter, *http.Request) {
				Fail("this is no item of the share jail")
			})(tape, r)
		}

		// expectSet expects exactly these keys to be written
		expectSet := func(metadata map[string]string) {
			gatewayClient.EXPECT().SetArbitraryMetadata(mock.Anything, mock.MatchedBy(func(req *provider.SetArbitraryMetadataRequest) bool {
				got := req.GetArbitraryMetadata().GetMetadata()
				if len(got) != len(metadata) {
					return false
				}
				for k, v := range metadata {
					if got[namespace+k] != v {
						return false
					}
				}
				return req.GetRef().GetResourceId().GetOpaqueId() == itemID
			})).Return(&provider.SetArbitraryMetadataResponse{Status: status.NewOK(context.Background())}, nil)
		}

		// expectUnset expects exactly these keys to be removed
		expectUnset := func(keys ...string) {
			gatewayClient.EXPECT().UnsetArbitraryMetadata(mock.Anything, mock.MatchedBy(func(req *provider.UnsetArbitraryMetadataRequest) bool {
				got := slices.Clone(req.GetArbitraryMetadataKeys())
				slices.Sort(got)
				want := make([]string, 0, len(keys))
				for _, key := range keys {
					want = append(want, namespace+key)
				}
				slices.Sort(want)
				return req.GetRef().GetResourceId().GetOpaqueId() == itemID && slices.Equal(got, want)
			})).Return(&provider.UnsetArbitraryMetadataResponse{Status: status.NewOK(context.Background())}, nil)
		}

		It("writes the properties the body names and keeps the others", func() {
			expectSet(map[string]string{
				"contoso_project/status":   "s:Done & dusted",
				"contoso_project/priority": "n:7",
				"contoso_project/ratio":    "n:0.50",
				"contoso_project/done":     "b:true",
				"contoso_project/due":      "d:2027-03-01T00:00:00Z",
				"contoso_project/labels":   `S:["urgent","customer"]`,
				"contoso_project/sizes":    `N:[1,2]`,
				"contoso_project/site":     "g:52.5,13.4,58",
			})

			patch(`{"contoso_project": {
				"status": "Done & dusted", "priority": 7, "ratio": 0.50, "done": true,
				"due": "2027-03-01T01:00:00+01:00", "labels": ["urgent", "customer"], "sizes": [1, 2],
				"site": {"latitude": 52.5, "longitude": 13.4, "altitude": 58}
			}}`)

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			item := answer()
			Expect(item).To(HaveKeyWithValue("id", storageID+"$"+spaceID+"!"+itemID))
			Expect(item).NotTo(HaveKey("acme_review"))
			Expect(item["contoso_project"]).To(Equal(map[string]any{
				"status":   "Done & dusted",
				"priority": json.Number("7"),
				"ratio":    json.Number("0.50"),
				"done":     true,
				"due":      "2027-03-01T00:00:00Z",
				"labels":   []any{"urgent", "customer"},
				"sizes":    []any{json.Number("1"), json.Number("2")},
				"site":     map[string]any{"latitude": json.Number("52.5"), "longitude": json.Number("13.4"), "altitude": json.Number("58")},
			}))
		})

		It("removes a property set to null", func() {
			expectSet(map[string]string{"contoso_project/status": "s:draft"})
			expectUnset("contoso_project/due")

			patch(`{"contoso_project": {"status": "draft", "due": null, "done": null}}`)

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()["contoso_project"]).To(Equal(map[string]any{"status": "draft", "priority": json.Number("3")}))
		})

		It("removes a schema extension set to null, with the values no definition reads", func() {
			expectUnset("contoso_project/status", "contoso_project/priority", "contoso_project/due", "contoso_project/owner")

			patch(`{"contoso_project": null}`)

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).NotTo(HaveKey("contoso_project"))
		})

		It("writes two schema extensions at once", func() {
			expectSet(map[string]string{"contoso_project/priority": "n:1", "acme_review/state": "s:closed"})

			patch(`{"contoso_project": {"priority": 1}, "acme_review": {"state": "closed"}}`)

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()["acme_review"]).To(Equal(map[string]any{"state": "closed"}))
		})

		DescribeTable("rejects with 400",
			func(body string) {
				patch(body)
				Expect(tape.Code).To(Equal(http.StatusBadRequest), tape.Body.String())
			},
			Entry("a body that is no object", `[]`),
			Entry("an empty body", `{}`),
			Entry("a schema extension that is not defined", `{"contoso_other": {"status": "x"}}`),
			Entry("another property of the item", `{"name": "b.txt"}`),
			Entry("another property next to a schema extension", `{"contoso_project": {"status": "x"}, "name": "b.txt"}`),
			Entry("a schema extension that is no object", `{"contoso_project": "x"}`),
			Entry("a schema extension without a property", `{"contoso_project": {}}`),
			Entry("a property that is not defined", `{"contoso_project": {"owner": "alice"}}`),
			Entry("the removal of a property that is not defined", `{"contoso_project": {"owner": null}}`),
			Entry("a property name in another case", `{"contoso_project": {"Status": "x"}}`),
			Entry("a number for a string", `{"contoso_project": {"status": 3}}`),
			Entry("a string for a whole number", `{"contoso_project": {"priority": "3"}}`),
			Entry("a decimal for a whole number", `{"contoso_project": {"priority": 3.5}}`),
			Entry("a whole number beyond 2^53", `{"contoso_project": {"priority": 9007199254740993}}`),
			Entry("a string for a boolean", `{"contoso_project": {"done": "true"}}`),
			Entry("a string that is no date-time", `{"contoso_project": {"due": "next week"}}`),
			Entry("a single value for a collection", `{"contoso_project": {"labels": "urgent"}}`),
			Entry("a collection for a single value", `{"contoso_project": {"status": ["a"]}}`),
			Entry("a collection with a value of another type", `{"contoso_project": {"sizes": [1, "two"]}}`),
			Entry("a collection with a null", `{"contoso_project": {"labels": ["a", null]}}`),
			Entry("a position without a longitude", `{"contoso_project": {"site": {"latitude": 52.5}}}`),
			Entry("a position out of range", `{"contoso_project": {"site": {"latitude": 95, "longitude": 13.4}}}`),
			Entry("a position with another member", `{"contoso_project": {"site": {"latitude": 52.5, "longitude": 13.4, "name": "x"}}}`),
		)

		It("answers 403 without the permission to write", func() {
			permissions = &provider.ResourcePermissions{Stat: true}
			patch(`{"contoso_project": {"status": "x"}}`)
			Expect(tape.Code).To(Equal(http.StatusForbidden))
		})

		It("answers 423 for a locked item", func() {
			gatewayClient.EXPECT().SetArbitraryMetadata(mock.Anything, mock.Anything).
				Return(&provider.SetArbitraryMetadataResponse{Status: &rpc.Status{Code: rpc.Code_CODE_LOCKED}}, nil)
			patch(`{"contoso_project": {"status": "x"}}`)
			Expect(tape.Code).To(Equal(http.StatusLocked))
		})

		It("hands an item of the share jail to its own update", func() {
			r := httptest.NewRequest(http.MethodPatch, "/graph/v1beta1/drives/d/items/i", strings.NewReader(`{"@UI.Hidden": true}`))
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("driveID", "a0ca6a90-a365-4782-871e-d44447bbc668$a0ca6a90-a365-4782-871e-d44447bbc668")
			rctx.URLParams.Add("itemID", "a0ca6a90-a365-4782-871e-d44447bbc668$a0ca6a90-a365-4782-871e-d44447bbc668!share")
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			called := false
			svc.UpdateDriveItem(func(http.ResponseWriter, *http.Request) { called = true })(tape, r)
			Expect(called).To(BeTrue())
		})
	})
})
