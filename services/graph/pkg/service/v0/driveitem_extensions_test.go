package svc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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

	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/typedmetadata"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/pkg/shared"
	"github.com/opencloud-eu/opencloud/services/graph/mocks"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/config/defaults"
	identitymocks "github.com/opencloud-eu/opencloud/services/graph/pkg/identity/mocks"
	"github.com/opencloud-eu/opencloud/services/graph/pkg/metrics"
	service "github.com/opencloud-eu/opencloud/services/graph/pkg/service/v0"
)

var _ = Describe("Open extensions of a driveItem", func() {
	const (
		project   = "com.example.project"
		namespace = "http://opencloud.eu/ns/extensions/"
	)

	var (
		svc           service.Service
		gatewayClient *cs3mocks.GatewayAPIClient
		tape          *httptest.ResponseRecorder

		storageID, spaceID, itemID string
		stored, types              map[string]string
		permissions                *provider.ResourcePermissions
	)

	request := func(method, extension, body string) *http.Request {
		r := httptest.NewRequest(method, "/graph/v1beta1/drives/d/items/i/extensions/"+extension, strings.NewReader(body))
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("driveID", storageID+"$"+spaceID)
		rctx.URLParams.Add("itemID", storageID+"$"+spaceID+"!"+itemID)
		rctx.URLParams.Add("extensionName", extension)
		return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	}

	answer := func() map[string]any {
		GinkgoHelper()
		var out map[string]any
		dec := json.NewDecoder(tape.Body)
		dec.UseNumber()
		Expect(dec.Decode(&out)).To(Succeed(), tape.Body.String())
		return out
	}

	// expectSet expects exactly these keys to be written, with exactly these types
	expectSet := func(metadata map[string]string, types map[string]string) {
		gatewayClient.EXPECT().SetArbitraryMetadata(mock.Anything, mock.MatchedBy(func(req *provider.SetArbitraryMetadataRequest) bool {
			got := map[string]string{}
			for k, v := range req.GetArbitraryMetadata().GetMetadata() {
				got[strings.TrimPrefix(k, namespace)] = v
			}
			gotTypes := map[string]string{}
			for k, v := range typedmetadata.TypesFromOpaque(req.GetOpaque()) {
				gotTypes[strings.TrimPrefix(k, namespace)] = v
			}
			if types == nil {
				types = map[string]string{}
			}
			return req.GetRef().GetResourceId().GetOpaqueId() == itemID && reflect.DeepEqual(got, metadata) && reflect.DeepEqual(gotTypes, types)
		})).Return(&provider.SetArbitraryMetadataResponse{Status: status.NewOK(context.Background())}, nil)
	}

	// expectUnset expects exactly these keys to be removed
	expectUnset := func(keys ...string) {
		gatewayClient.EXPECT().UnsetArbitraryMetadata(mock.Anything, mock.MatchedBy(func(req *provider.UnsetArbitraryMetadataRequest) bool {
			return req.GetRef().GetResourceId().GetOpaqueId() == itemID &&
				len(req.GetArbitraryMetadataKeys()) == len(keys) && containsAll(req.GetArbitraryMetadataKeys(), keys)
		})).Return(&provider.UnsetArbitraryMetadataResponse{Status: status.NewOK(context.Background())}, nil)
	}

	BeforeEach(func() {
		storageID, spaceID, itemID = uuid.NewString(), uuid.NewString(), uuid.NewString()
		stored = map[string]string{
			namespace + project + "/status":   "reviewed",
			namespace + project + "/priority": "3",
			namespace + project + "/due":      "2026-10-01T00:00:00Z",
			namespace + project + "/done":     "true",
			// a stale type and a type nobody knows: both are read as the string they are
			namespace + project + "/legacy":  "high",
			namespace + project + "/vector":  "[1,2]",
			namespace + "org.other.app/note": "hello",
			"tags":                           "a,b",
		}
		types = map[string]string{
			namespace + project + "/priority": "double",
			namespace + project + "/done":     "boolean",
			namespace + project + "/legacy":   "double",
			namespace + project + "/vector":   "vector",
		}
		permissions = &provider.ResourcePermissions{Stat: true, InitiateFileUpload: true}

		gatewayClient = cs3mocks.NewGatewayAPIClient(GinkgoT())
		gatewayClient.EXPECT().Stat(mock.Anything, mock.Anything).RunAndReturn(func(context.Context, *provider.StatRequest, ...grpc.CallOption) (*provider.StatResponse, error) {
			return &provider.StatResponse{
				Status: status.NewOK(context.Background()),
				Info: &provider.ResourceInfo{
					Id:                &provider.ResourceId{StorageId: storageID, SpaceId: spaceID, OpaqueId: itemID},
					PermissionSet:     permissions,
					ArbitraryMetadata: &provider.ArbitraryMetadata{Metadata: stored},
					Opaque:            typedmetadata.AppendTypesToOpaque(nil, types),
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
		)
		Expect(err).ToNot(HaveOccurred())
	})

	Describe("reading", func() {
		It("returns an extension with its properties in their JSON type", func() {
			svc.GetDriveItemExtension(tape, request(http.MethodGet, project, ""))

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).To(Equal(map[string]any{
				"extensionName": project,
				"status":        "reviewed",
				"priority":      json.Number("3"),
				"due":           "2026-10-01T00:00:00Z",
				"done":          true,
				"legacy":        "high",
				"vector":        "[1,2]",
			}))
		})

		DescribeTable("renders a stored value in its JSON type",
			func(raw, name, expected string) {
				stored = map[string]string{namespace + project + "/p": raw}
				types = map[string]string{namespace + project + "/p": name}
				svc.GetDriveItemExtension(tape, request(http.MethodGet, project, ""))
				Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
				Expect(tape.Body.String()).To(MatchJSON(`{"extensionName": "` + project + `", ` + expected + `}`))
			},
			Entry("a number", "1.5", "double", `"p": 1.5`),
			Entry("list of strings", `["a","b"]`, "string[]", `"p": ["a", "b"]`),
			Entry("list of booleans", `[true,false]`, "boolean[]", `"p": [true, false]`),
			Entry("list of numbers", `[1,2.5]`, "double[]", `"p": [1, 2.5]`),
			Entry("a number that is none", "high", "double", `"p": "high"`),
			Entry("a type nobody knows", "2026-12-28", "date", `"p": "2026-12-28"`),
		)

		It("lists the extensions by name", func() {
			svc.ListDriveItemExtensions(tape, request(http.MethodGet, "", ""))

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			value := answer()["value"].([]any)
			Expect(value).To(HaveLen(2))
			Expect(value[0].(map[string]any)["extensionName"]).To(Equal(project))
			Expect(value[1]).To(Equal(map[string]any{"extensionName": "org.other.app", "note": "hello"}))
		})

		It("answers 404 for an extension the item does not have", func() {
			svc.GetDriveItemExtension(tape, request(http.MethodGet, "com.example.none", ""))
			Expect(tape.Code).To(Equal(http.StatusNotFound))
		})

		It("answers 400 for a name that is no extension name", func() {
			svc.GetDriveItemExtension(tape, request(http.MethodGet, "project", ""))
			Expect(tape.Code).To(Equal(http.StatusBadRequest))
		})
	})

	Describe("writing", func() {
		It("merges: writes what the body names, removes null, keeps the rest", func() {
			expectSet(map[string]string{project + "/status": "approved", project + "/assignee": "alice"}, nil)
			expectUnset(namespace + project + "/priority")

			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{
				"status": "approved",
				"assignee": "alice",
				"priority": null
			}`))

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).To(Equal(map[string]any{
				"extensionName": project,
				"status":        "approved",
				"assignee":      "alice",
				"due":           "2026-10-01T00:00:00Z",
				"done":          true,
				"legacy":        "high",
				"vector":        "[1,2]",
			}))
		})

		It("a property written with another type takes it", func() {
			expectSet(map[string]string{project + "/priority": "hoch"}, nil)
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{"priority": "hoch"}`))
			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			got := answer()
			Expect(got["priority"]).To(Equal("hoch"))
		})

		DescribeTable("stores a value under the type it has in JSON",
			func(body, raw, name string) {
				var storedTypes map[string]string
				if name != "" {
					storedTypes = map[string]string{project + "/p": name}
				}
				expectSet(map[string]string{project + "/p": raw}, storedTypes)
				svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, body))
				Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			},
			Entry("a string", `{"p": "2026-10-01T12:00:00+02:00"}`, "2026-10-01T12:00:00+02:00", ""),
			Entry("a boolean", `{"p": false}`, "false", "boolean"),
			Entry("a number is a double", `{"p": 3}`, "3", "double"),
			Entry("a number with a fraction", `{"p": 3.50}`, "3.5", "double"),
			Entry("a list of strings", `{"p": ["urgent", "customer"]}`, `["urgent","customer"]`, "string[]"),
			Entry("a list of numbers", `{"p": [1, 2.50]}`, `[1,2.5]`, "double[]"),
			Entry("a list of booleans", `{"p": [true, false]}`, `[true,false]`, "boolean[]"),
			Entry("an empty list", `{"p": []}`, `[]`, "string[]"),
		)

		It("returns what it wrote with its types", func() {
			gatewayClient.EXPECT().SetArbitraryMetadata(mock.Anything, mock.Anything).
				Return(&provider.SetArbitraryMetadataResponse{Status: status.NewOK(context.Background())}, nil)
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, "com.example.fresh", `{
				"sizes": [1, 2],
				"flags": [true, false],
				"tags": ["a & b"],
				"count": 3,
				"ratio": 0.5
			}`))
			Expect(tape.Code).To(Equal(http.StatusCreated), tape.Body.String())
			Expect(tape.Body.String()).To(MatchJSON(`{
				"extensionName": "com.example.fresh",
				"sizes": [1, 2],
				"flags": [true, false],
				"tags": ["a & b"],
				"count": 3,
				"ratio": 0.5
			}`))
		})

		DescribeTable("answers 400 and writes nothing",
			func(body string) {
				svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, body))
				Expect(tape.Code).To(Equal(http.StatusBadRequest), tape.Body.String())
			},
			Entry("no JSON", `status`),
			Entry("a property name with a dot", `{"due.date": "x"}`),
			Entry("a property name with a hyphen", `{"due-date": "x"}`),
			Entry("another extension name in the body", `{"extensionName": "com.example.other", "status": "x"}`),
			Entry("another type in the body", `{"@odata.type": "#microsoft.graph.message", "status": "x"}`),
			Entry("an object", `{"assignee": {"name": "alice"}}`),
			Entry("a list of mixed types", `{"tags": ["a", 1]}`),
			Entry("a nested list", `{"tags": [["a"]]}`),
			Entry("a list with an object", `{"tags": [{"a": 1}]}`),
			Entry("a type annotation on a property", `{"priority": 3, "priority@odata.type": "#Int64"}`),
			Entry("a number too large to store", `{"priority": 1e999}`),
		)

		It("takes the extension as it was read: its name and its type are no properties", func() {
			expectSet(map[string]string{project + "/status": "approved"}, nil)
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{
				"@odata.type": "#microsoft.graph.openTypeExtension",
				"extensionName": "com.example.project",
				"status": "approved"
			}`))
			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).To(HaveKeyWithValue("status", "approved"))
		})

		It("answers 201 for the first property of an extension", func() {
			expectSet(map[string]string{"com.example.fresh/a": "false"}, map[string]string{"com.example.fresh/a": "boolean"})
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, "com.example.fresh", `{"a": false}`))
			Expect(tape.Code).To(Equal(http.StatusCreated), tape.Body.String())
			Expect(answer()).To(Equal(map[string]any{"extensionName": "com.example.fresh", "a": false}))
		})

		It("answers 400 when nothing would be stored for a new extension", func() {
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, "com.example.fresh", `{"a": null}`))
			Expect(tape.Code).To(Equal(http.StatusBadRequest))
		})

		It("answers 403 without the permission to write", func() {
			permissions = &provider.ResourcePermissions{Stat: true}
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{"status": "x"}`))
			Expect(tape.Code).To(Equal(http.StatusForbidden))
		})

		It("answers 423 for a locked item", func() {
			gatewayClient.EXPECT().SetArbitraryMetadata(mock.Anything, mock.Anything).
				Return(&provider.SetArbitraryMetadataResponse{Status: &rpc.Status{Code: rpc.Code_CODE_LOCKED}}, nil)
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{"status": "x"}`))
			Expect(tape.Code).To(Equal(http.StatusLocked))
		})
	})

	Describe("creating", func() {
		It("creates the extension the body names and answers 201 with it", func() {
			expectSet(map[string]string{"com.example.fresh/theme": "dark", "com.example.fresh/size": "3"}, map[string]string{"com.example.fresh/size": "double"})
			svc.CreateDriveItemExtension(tape, request(http.MethodPost, "", `{
				"@odata.type": "microsoft.graph.openTypeExtension",
				"extensionName": "com.example.fresh",
				"theme": "dark",
				"size": 3
			}`))
			Expect(tape.Code).To(Equal(http.StatusCreated), tape.Body.String())
			Expect(answer()).To(Equal(map[string]any{
				"extensionName": "com.example.fresh",
				"theme":         "dark",
				"size":          json.Number("3"),
			}))
		})

		It("answers 409 for an extension the item already has", func() {
			svc.CreateDriveItemExtension(tape, request(http.MethodPost, "", `{"extensionName": "com.example.project", "status": "x"}`))
			Expect(tape.Code).To(Equal(http.StatusConflict), tape.Body.String())
		})

		DescribeTable("answers 400 and writes nothing",
			func(body string) {
				svc.CreateDriveItemExtension(tape, request(http.MethodPost, "", body))
				Expect(tape.Code).To(Equal(http.StatusBadRequest), tape.Body.String())
			},
			Entry("no extension name", `{"theme": "dark"}`),
			Entry("a name that is no extension name", `{"extensionName": "fresh", "theme": "dark"}`),
			Entry("a name that is no string", `{"extensionName": 3, "theme": "dark"}`),
			Entry("no property", `{"extensionName": "com.example.fresh"}`),
			Entry("another type", `{"@odata.type": "microsoft.graph.message", "extensionName": "com.example.fresh", "theme": "dark"}`),
		)
	})

	Describe("updating", func() {
		It("merges into the extension and answers 200 with it", func() {
			expectSet(map[string]string{project + "/status": "approved"}, nil)
			expectUnset(namespace + project + "/priority")
			svc.UpdateDriveItemExtension(tape, request(http.MethodPatch, project, `{"status": "approved", "priority": null}`))
			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			got := answer()
			Expect(got).To(HaveKeyWithValue("status", "approved"))
			Expect(got).NotTo(HaveKey("priority"))
		})

		It("answers 404 for an extension the item does not have", func() {
			svc.UpdateDriveItemExtension(tape, request(http.MethodPatch, "com.example.fresh", `{"theme": "dark"}`))
			Expect(tape.Code).To(Equal(http.StatusNotFound), tape.Body.String())
		})

		It("answers 400 for another extension name in the body", func() {
			svc.UpdateDriveItemExtension(tape, request(http.MethodPatch, project, `{"extensionName": "com.example.other", "status": "x"}`))
			Expect(tape.Code).To(Equal(http.StatusBadRequest), tape.Body.String())
		})
	})

	Describe("deleting", func() {
		It("removes every key of the extension", func() {
			expectUnset(
				namespace+project+"/status", namespace+project+"/priority", namespace+project+"/due",
				namespace+project+"/done", namespace+project+"/legacy", namespace+project+"/vector",
			)
			svc.DeleteDriveItemExtension(tape, request(http.MethodDelete, project, ""))
			Expect(tape.Code).To(Equal(http.StatusNoContent), tape.Body.String())
		})

		It("answers 404 for an extension the item does not have", func() {
			svc.DeleteDriveItemExtension(tape, request(http.MethodDelete, "com.example.none", ""))
			Expect(tape.Code).To(Equal(http.StatusNotFound))
		})
	})
})

func containsAll(got, want []string) bool {
	seen := map[string]bool{}
	for _, g := range got {
		seen[g] = true
	}
	for _, w := range want {
		if !seen[w] {
			return false
		}
	}
	return true
}
