package svc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	cs3mocks "github.com/opencloud-eu/reva/v3/tests/cs3mocks/mocks"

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
		stored                     map[string]string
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

	// expectSet expects exactly these keys to be written
	expectSet := func(metadata map[string]string) {
		gatewayClient.EXPECT().SetArbitraryMetadata(mock.Anything, mock.MatchedBy(func(req *provider.SetArbitraryMetadataRequest) bool {
			got := req.GetArbitraryMetadata().GetMetadata()
			if len(got) != len(metadata) {
				return false
			}
			for k, v := range metadata {
				if got[k] != v {
					return false
				}
			}
			return req.GetRef().GetResourceId().GetOpaqueId() == itemID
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
			namespace + project + "/status":   "s+:reviewed",
			namespace + project + "/priority": "n:3",
			namespace + project + "/due":      "d:2026-10-01T00:00:00Z",
			namespace + project + "/done":     "b:true",
			// no reader understands these two, they are skipped
			namespace + project + "/legacy":  "reviewed",
			namespace + project + "/future":  "x:1",
			namespace + "org.other.app/note": "s:hello",
			"tags":                           "a,b",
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
		It("returns an extension with the types of its properties", func() {
			svc.GetDriveItemExtension(tape, request(http.MethodGet, project, ""))

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).To(Equal(map[string]any{
				"extensionName":                 project,
				"status":                        "reviewed",
				"status@libre.graph.searchable": true,
				"priority":                      json.Number("3"),
				"due":                           "2026-10-01T00:00:00Z",
				"due@odata.type":                "#DateTimeOffset",
				"done":                          true,
			}))
		})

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
			expectSet(map[string]string{
				namespace + project + "/status":   "s:approved",
				namespace + project + "/assignee": "s+:alice",
			})
			expectUnset(namespace + project + "/priority")

			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{
				"status": "approved",
				"assignee": "alice", "assignee@libre.graph.searchable": true,
				"priority": null
			}`))

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).To(Equal(map[string]any{
				"extensionName":                   project,
				"status":                          "approved",
				"assignee":                        "alice",
				"assignee@libre.graph.searchable": true,
				"due":                             "2026-10-01T00:00:00Z",
				"due@odata.type":                  "#DateTimeOffset",
				"done":                            true,
			}))
		})

		It("a string written without the mark is not searchable any more", func() {
			expectSet(map[string]string{namespace + project + "/status": "s:reviewed"})
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{"status": "reviewed"}`))
			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).NotTo(HaveKey("status@libre.graph.searchable"))
		})

		It("a property written with another type takes it", func() {
			expectSet(map[string]string{namespace + project + "/priority": "s:hoch"})
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{"priority": "hoch"}`))
			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()["priority"]).To(Equal("hoch"))
		})

		It("keeps the spelling of a number and takes a date-time by its annotation", func() {
			expectSet(map[string]string{
				namespace + project + "/ratio": "n:3.0",
				namespace + project + "/start": "d:2026-10-01T10:00:00Z",
				namespace + project + "/plain": "s:2026-10-01T12:00:00+02:00",
			})
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{
				"ratio": 3.0,
				"start": "2026-10-01T12:00:00+02:00", "start@odata.type": "#DateTimeOffset",
				"plain": "2026-10-01T12:00:00+02:00"
			}`))
			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
		})

		It("takes lists of one type and returns them as it got them", func() {
			expectSet(map[string]string{
				namespace + project + "/labels": `S+:["urgent","customer"]`,
				namespace + project + "/sizes":  `N:[1,2.50]`,
				namespace + project + "/flags":  `B:[true,false]`,
				namespace + project + "/dates":  `D:["2026-10-01T10:00:00Z"]`,
				namespace + project + "/none":   `S:[]`,
			})
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{
				"labels": ["urgent", "customer"], "labels@libre.graph.searchable": true,
				"sizes": [1, 2.50],
				"flags": [true, false],
				"dates": ["2026-10-01T12:00:00+02:00"], "dates@odata.type": "#Collection(DateTimeOffset)",
				"none": []
			}`))

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			got := answer()
			Expect(got["labels"]).To(Equal([]any{"urgent", "customer"}))
			Expect(got["labels@libre.graph.searchable"]).To(Equal(true))
			Expect(got["sizes"]).To(Equal([]any{json.Number("1"), json.Number("2.50")}))
			Expect(got["flags"]).To(Equal([]any{true, false}))
			Expect(got["dates"]).To(Equal([]any{"2026-10-01T10:00:00Z"}))
			Expect(got["dates@odata.type"]).To(Equal("#Collection(DateTimeOffset)"))
			Expect(got["none"]).To(Equal([]any{}))
		})

		It("takes a position by its annotation and returns it with it", func() {
			expectSet(map[string]string{
				namespace + project + "/site":   "g:52.5,13.4",
				namespace + project + "/summit": "g:46.5,8,4478.5",
			})
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{
				"site": {"latitude": 52.5, "longitude": 13.4}, "site@odata.type": "#microsoft.graph.geoCoordinates",
				"summit": {"latitude": 46.5, "longitude": 8, "altitude": 4478.5}, "summit@odata.type": "#microsoft.graph.geoCoordinates"
			}`))

			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			got := answer()
			Expect(got["site"]).To(Equal(map[string]any{"latitude": json.Number("52.5"), "longitude": json.Number("13.4")}))
			Expect(got["site@odata.type"]).To(Equal("#microsoft.graph.geoCoordinates"))
			Expect(got["summit"]).To(Equal(map[string]any{"latitude": json.Number("46.5"), "longitude": json.Number("8"), "altitude": json.Number("4478.5")}))
		})

		It("answers 201 for the first property of an extension", func() {
			expectSet(map[string]string{namespace + "com.example.fresh/a": "b:false"})
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, "com.example.fresh", `{"a": false}`))
			Expect(tape.Code).To(Equal(http.StatusCreated), tape.Body.String())
			Expect(answer()).To(Equal(map[string]any{"extensionName": "com.example.fresh", "a": false}))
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
			Entry("a position without its annotation", `{"site": {"latitude": 52.5, "longitude": 13.4}}`),
			Entry("a position without a longitude", `{"site": {"latitude": 52.5}, "site@odata.type": "#microsoft.graph.geoCoordinates"}`),
			Entry("a position out of range", `{"site": {"latitude": 95, "longitude": 13.4}, "site@odata.type": "#microsoft.graph.geoCoordinates"}`),
			Entry("a position with another member", `{"site": {"latitude": 52.5, "longitude": 13.4, "name": "x"}, "site@odata.type": "#microsoft.graph.geoCoordinates"}`),
			Entry("a searchable position", `{"site": {"latitude": 52.5, "longitude": 13.4}, "site@odata.type": "#microsoft.graph.geoCoordinates", "site@libre.graph.searchable": true}`),
			Entry("a list of mixed types", `{"tags": ["a", 1]}`),
			Entry("a nested list", `{"tags": [["a"]]}`),
			Entry("a list with an object", `{"tags": [{"a": 1}]}`),
			Entry("a list that does not match its type", `{"tags": ["a"], "tags@odata.type": "#Collection(Int64)"}`),
			Entry("a list typed as a scalar", `{"tags": ["a"], "tags@odata.type": "#String"}`),
			Entry("a searchable list of numbers", `{"sizes": [1, 2], "sizes@libre.graph.searchable": true}`),
			Entry("a date-time that is none", `{"due": "next week", "due@odata.type": "#DateTimeOffset"}`),
			Entry("a type the value does not have", `{"priority": 3, "priority@odata.type": "#String"}`),
			Entry("an integer type on a decimal", `{"priority": 3.5, "priority@odata.type": "#Int64"}`),
			Entry("the searchable mark on a number", `{"priority": 3, "priority@libre.graph.searchable": true}`),
			Entry("a searchable mark that is no boolean", `{"status": "x", "status@libre.graph.searchable": "yes"}`),
			Entry("an annotation without its property", `{"status@libre.graph.searchable": true}`),
			Entry("an unknown annotation", `{"status": "x", "status@example.unit": "kg"}`),
		)

		It("takes the extension as it was read: its name and its type are no properties", func() {
			expectSet(map[string]string{namespace + project + "/status": "s:approved"})
			svc.UpsertDriveItemExtension(tape, request(http.MethodPut, project, `{
				"@odata.type": "#microsoft.graph.openTypeExtension",
				"extensionName": "com.example.project",
				"status": "approved"
			}`))
			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).To(HaveKeyWithValue("status", "approved"))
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
			expectSet(map[string]string{
				namespace + "com.example.fresh/theme": "s:dark",
				namespace + "com.example.fresh/size":  "n:3",
			})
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
			expectSet(map[string]string{namespace + project + "/status": "s:approved"})
			expectUnset(namespace + project + "/priority")
			svc.UpdateDriveItemExtension(tape, request(http.MethodPatch, project, `{"status": "approved", "priority": null}`))
			Expect(tape.Code).To(Equal(http.StatusOK), tape.Body.String())
			Expect(answer()).To(Equal(map[string]any{
				"extensionName":  project,
				"status":         "approved",
				"due":            "2026-10-01T00:00:00Z",
				"due@odata.type": "#DateTimeOffset",
				"done":           true,
			}))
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
		It("removes every key of the extension, the unreadable ones too", func() {
			expectUnset(
				namespace+project+"/status", namespace+project+"/priority", namespace+project+"/due",
				namespace+project+"/done", namespace+project+"/legacy", namespace+project+"/future",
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
