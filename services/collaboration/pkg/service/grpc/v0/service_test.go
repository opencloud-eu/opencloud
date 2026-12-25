package service_test

import (
	"context"
	"net/url"
	"strconv"
	"time"

	appproviderv1beta1 "github.com/cs3org/go-cs3apis/cs3/app/provider/v1beta1"
	authpb "github.com/cs3org/go-cs3apis/cs3/auth/provider/v1beta1"
	gatewayv1beta1 "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	userv1beta1 "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	rpcv1beta1 "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	providerv1beta1 "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/rgrpc/status"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
	cs3mocks "github.com/opencloud-eu/opencloud/reva/tests/cs3mocks/mocks"
	"github.com/stretchr/testify/mock"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/collaboration/mocks"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/config"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/helpers"
	"github.com/opencloud-eu/opencloud/services/collaboration/pkg/middleware"
	service "github.com/opencloud-eu/opencloud/services/collaboration/pkg/service/grpc/v0"
)

// Based on https://github.com/cs3org/reva/blob/b99ad4865401144a981d4cfd1ae28b5a018ea51d/pkg/token/manager/jwt/jwt.go#L82
func MintToken(u *userv1beta1.User, secret string, nowTime time.Time) string {
	scopes := make(map[string]*authpb.Scope)
	scopes["user"] = &authpb.Scope{
		Resource: &types.OpaqueEntry{
			Decoder: "json",
			Value:   []byte("{\"Path\":\"/\"}"),
		},
		Role: authpb.Role_ROLE_OWNER,
	}

	claims := jwt.MapClaims{
		"exp":   nowTime.Add(5 * time.Hour).Unix(),
		"iss":   "myself",
		"aud":   "reva",
		"iat":   nowTime.Unix(),
		"user":  u,
		"scope": scopes,
	}
	/*
		claims := claims{
			StandardClaims: jwt.RegisteredClaims{
				ExpiresAt: time.Now().Add(5 * time.Hour),
				Issuer:    "myself",
				Audience:  "reva",
				IssuedAt:  time.Now(),
			},
			User:  u,
			Scope: scopes,
		}
	*/

	t := jwt.NewWithClaims(jwt.GetSigningMethod("HS256"), claims)

	tkn, _ := t.SignedString([]byte(secret))

	return tkn
}

// lockedBy returns the lock a WOPI session of the app appName holds on the file it edits
func lockedBy(appName string) *providerv1beta1.Lock {
	return &providerv1beta1.Lock{
		LockId:  "lock-id",
		AppName: appName,
		Type:    providerv1beta1.LockType_LOCK_TYPE_WRITE,
	}
}

var _ = Describe("Discovery", func() {
	var (
		cfg           *config.Config
		gatewayClient *cs3mocks.GatewayAPIClient
		srv           *service.Service
		srvTear       func()
	)

	BeforeEach(func() {
		cfg = &config.Config{
			TokenManager: &config.TokenManager{JWTSecret: "jwtSecret"},
		}
		gatewayClient = &cs3mocks.GatewayAPIClient{}

		gatewaySelector := mocks.NewSelectable[gatewayv1beta1.GatewayAPIClient](GinkgoT())
		gatewaySelector.On("Next").Return(gatewayClient, nil)

		appURLs := helpers.NewAppURLs()
		appURLs.Store(map[string]map[string]string{
			"view": {
				".pdf":  "https://cloud.opencloud.test/hosting/wopi/word/view",
				".djvu": "https://cloud.opencloud.test/hosting/wopi/word/view",
				".docx": "https://cloud.opencloud.test/hosting/wopi/word/view",
				".xls":  "https://cloud.opencloud.test/hosting/wopi/cell/view",
				".xlsb": "https://cloud.opencloud.test/hosting/wopi/cell/view",
			},
			"edit": {
				".docx":    "https://cloud.opencloud.test/hosting/wopi/word/edit",
				".invalid": "://cloud.opencloud.test/hosting/wopi/cell/edit",
			},
		})

		srv, srvTear, _ = service.NewHandler(
			service.Logger(log.NopLogger()),
			service.Config(cfg),
			service.AppURLs(appURLs),
			service.GatewaySelector(gatewaySelector),
		)
	})

	AfterEach(func() {
		srvTear()
	})

	Describe("OpenInApp", func() {
		It("Invalid access token", func() {
			ctx := context.Background()

			cfg.Wopi.WopiSrc = "https://wopi.opencloud.test"

			req := &appproviderv1beta1.OpenInAppRequest{
				ResourceInfo: &providerv1beta1.ResourceInfo{
					Id: &providerv1beta1.ResourceId{
						StorageId: "myStorage",
						OpaqueId:  "storageOpaque001",
						SpaceId:   "SpaceA",
					},
					Path: "/path/to/file",
				},
				ViewMode:    appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE,
				AccessToken: "goodAccessToken",
			}

			gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
				Status: status.NewOK(ctx),
				User: &userv1beta1.User{
					Id: &userv1beta1.UserId{
						Idp:      "myIdp",
						OpaqueId: "opaque001",
						Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
					},
					Username: "username",
				},
			}, nil)

			resp, err := srv.OpenInApp(ctx, req)
			Expect(err).To(HaveOccurred())
			Expect(resp).To(BeNil())
		})

		DescribeTable(
			"Success",
			func(appName, lang string, disableChat bool, expectedAppUrl string) {
				ctx := context.Background()
				nowTime := time.Now()

				cfg.Wopi.WopiSrc = "https://wopi.opencloud.test"
				cfg.Wopi.Secret = "my_supa_secret"
				cfg.Wopi.DisableChat = disableChat
				cfg.App.Name = appName
				cfg.App.Product = appName

				myself := &userv1beta1.User{
					Id: &userv1beta1.UserId{
						Idp:      "myIdp",
						OpaqueId: "opaque001",
						Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
					},
					Username: "username",
				}

				req := &appproviderv1beta1.OpenInAppRequest{
					ResourceInfo: &providerv1beta1.ResourceInfo{
						Id: &providerv1beta1.ResourceId{
							StorageId: "myStorage",
							OpaqueId:  "storageOpaque001",
							SpaceId:   "SpaceA",
						},
						Path: "/path/to/file.docx",
					},
					ViewMode:    appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE,
					AccessToken: MintToken(myself, cfg.TokenManager.JWTSecret, nowTime),
				}
				if lang != "" {
					req.Opaque = utils.AppendPlainToOpaque(req.Opaque, "lang", lang)
				}

				gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
					Status: status.NewOK(ctx),
					User:   myself,
				}, nil)

				resp, err := srv.OpenInApp(ctx, req)
				Expect(err).To(Succeed())
				Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
				Expect(resp.GetAppUrl().GetMethod()).To(Equal("POST"))
				Expect(resp.GetAppUrl().GetAppUrl()).To(Equal(expectedAppUrl))
				Expect(resp.GetAppUrl().GetFormParameters()["access_token_ttl"]).To(Equal(strconv.FormatInt(nowTime.Add(5*time.Hour).Unix()*1000, 10)))
			},
			Entry("Microsoft chat no lang", "Microsoft", "", false, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e"),
			Entry("Collabora chat no lang", "Collabora", "", false, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&closebutton=false"),
			Entry("OnlyOffice chat no lang", "OnlyOffice", "", false, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e"),
			Entry("Microsoft chat lang", "Microsoft", "de", false, "https://cloud.opencloud.test/hosting/wopi/word/edit?UI_LLCC=de-DE&WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e"),
			Entry("Collabora chat lang", "Collabora", "de", false, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&closebutton=false&lang=de-DE"),
			Entry("OnlyOffice chat lang", "OnlyOffice", "de", false, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&ui=de-DE"),
			Entry("Microsoft no chat no lang", "Microsoft", "", true, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&dchat=1"),
			Entry("Collabora no chat no lang", "Collabora", "", true, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&closebutton=false&dchat=1"),
			Entry("OnlyOffice no chat no lang", "OnlyOffice", "", true, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&dchat=1"),
			Entry("Microsoft no chat lang", "Microsoft", "de", true, "https://cloud.opencloud.test/hosting/wopi/word/edit?UI_LLCC=de-DE&WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&dchat=1"),
			Entry("Collabora no chat lang", "Collabora", "de", true, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&closebutton=false&dchat=1&lang=de-DE"),
			Entry("OnlyOffice no chat lang", "OnlyOffice", "de", true, "https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=https%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&dchat=1&ui=de-DE"),
		)
		DescribeTable(
			"Mobile view",
			func(product, edition string, enableMobile bool, viewMode appproviderv1beta1.ViewMode, mobile, expectedMobile string) {
				ctx := context.Background()
				nowTime := time.Now()

				cfg.Wopi.WopiSrc = "https://wopi.opencloud.test"
				cfg.Wopi.Secret = "my_supa_secret"
				cfg.Wopi.EnableMobile = enableMobile
				cfg.App.Name = product
				cfg.App.Product = product
				cfg.App.ProductEdition = edition

				myself := &userv1beta1.User{
					Id: &userv1beta1.UserId{
						Idp:      "myIdp",
						OpaqueId: "opaque001",
						Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
					},
					Username: "username",
				}

				req := &appproviderv1beta1.OpenInAppRequest{
					ResourceInfo: &providerv1beta1.ResourceInfo{
						Id: &providerv1beta1.ResourceId{
							StorageId: "myStorage",
							OpaqueId:  "storageOpaque001",
							SpaceId:   "SpaceA",
						},
						Path: "/path/to/file.docx",
					},
					ViewMode:    viewMode,
					AccessToken: MintToken(myself, cfg.TokenManager.JWTSecret, nowTime),
				}
				if mobile != "" {
					req.Opaque = utils.AppendPlainToOpaque(req.Opaque, "mobile", mobile)
				}

				gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
					Status: status.NewOK(ctx),
					User:   myself,
				}, nil)

				resp, err := srv.OpenInApp(ctx, req)
				Expect(err).To(Succeed())
				Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))

				appURL, err := url.Parse(resp.GetAppUrl().GetAppUrl())
				Expect(err).To(Succeed())
				Expect(appURL.Query().Get("mobile")).To(Equal(expectedMobile))
			},
			Entry("ee edits on mobile", "OnlyOffice", "ee", true, appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, "true", "true"),
			Entry("de edits on mobile", "OnlyOffice", "de", true, appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, "true", "true"),
			Entry("edition is matched case-insensitively", "OnlyOffice", "EE", true, appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, "true", "true"),
			Entry("ce does not edit on mobile", "OnlyOffice", "ce", true, appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, "true", ""),
			Entry("an empty edition is ce", "OnlyOffice", "", true, appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, "true", ""),
			Entry("ce reads on mobile", "OnlyOffice", "ce", true, appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, "true", "true"),
			Entry("disabled stays out of the url", "OnlyOffice", "ee", false, appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, "true", ""),
			Entry("without a mobile request nothing is added", "OnlyOffice", "ee", true, appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, "", ""),
			Entry("collabora does not get it", "Collabora", "ee", true, appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, "true", ""),
		)
		DescribeTable(
			"Collabora action",
			func(viewMode appproviderv1beta1.ViewMode, filePath, expectedPath string) {
				ctx := context.Background()
				nowTime := time.Now()

				cfg.Wopi.WopiSrc = "https://wopi.opencloud.test"
				cfg.Wopi.Secret = "my_supa_secret"
				cfg.App.Name = "Collabora"
				cfg.App.Product = "Collabora"

				myself := &userv1beta1.User{
					Id: &userv1beta1.UserId{
						Idp:      "myIdp",
						OpaqueId: "opaque001",
						Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
					},
					Username: "username",
				}

				req := &appproviderv1beta1.OpenInAppRequest{
					ResourceInfo: &providerv1beta1.ResourceInfo{
						Id: &providerv1beta1.ResourceId{
							StorageId: "myStorage",
							OpaqueId:  "storageOpaque001",
							SpaceId:   "SpaceA",
						},
						Path: filePath,
					},
					ViewMode:    viewMode,
					AccessToken: MintToken(myself, cfg.TokenManager.JWTSecret, nowTime),
				}

				gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
					Status: status.NewOK(ctx),
					User:   myself,
				}, nil)

				resp, err := srv.OpenInApp(ctx, req)
				Expect(err).To(Succeed())
				Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))

				appURL, err := url.Parse(resp.GetAppUrl().GetAppUrl())
				Expect(err).To(Succeed())
				Expect(appURL.Path).To(Equal(expectedPath))
			},
			Entry("read/write uses the edit action", appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, "/path/to/file.docx", "/hosting/wopi/word/edit"),
			Entry("read only uses the view action", appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, "/path/to/file.docx", "/hosting/wopi/word/view"),
			Entry("view only uses the view action", appproviderv1beta1.ViewMode_VIEW_MODE_VIEW_ONLY, "/path/to/file.docx", "/hosting/wopi/word/view"),
			Entry("read/write uses the view action when there is no edit action", appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, "/path/to/file.pdf", "/hosting/wopi/word/view"),
		)
		DescribeTable(
			"File in processing",
			func(product, appName string, lock *providerv1beta1.Lock, viewMode appproviderv1beta1.ViewMode, expectedCode rpcv1beta1.Code) {
				ctx := context.Background()
				nowTime := time.Now()

				cfg.Wopi.WopiSrc = "https://wopi.opencloud.test"
				cfg.Wopi.Secret = "my_supa_secret"
				cfg.App.Name = appName
				cfg.App.Product = product

				myself := &userv1beta1.User{
					Id: &userv1beta1.UserId{
						Idp:      "myIdp",
						OpaqueId: "opaque001",
						Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
					},
					Username: "username",
				}

				req := &appproviderv1beta1.OpenInAppRequest{
					ResourceInfo: &providerv1beta1.ResourceInfo{
						Id: &providerv1beta1.ResourceId{
							StorageId: "myStorage",
							OpaqueId:  "storageOpaque001",
							SpaceId:   "SpaceA",
						},
						Path:   "/path/to/file.docx",
						Opaque: utils.AppendPlainToOpaque(nil, "status", "processing"),
						Lock:   lock,
					},
					ViewMode:    viewMode,
					AccessToken: MintToken(myself, cfg.TokenManager.JWTSecret, nowTime),
				}

				gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
					Status: status.NewOK(ctx),
					User:   myself,
				}, nil)

				resp, err := srv.OpenInApp(ctx, req)
				Expect(err).To(Succeed())
				Expect(resp.GetStatus().GetCode()).To(Equal(expectedCode))
				if expectedCode == rpcv1beta1.Code_CODE_OK {
					Expect(resp.GetAppUrl().GetAppUrl()).ToNot(BeEmpty())
				} else {
					Expect(resp.GetStatus().GetMessage()).To(ContainSubstring("still being processed"))
					Expect(resp.GetAppUrl()).To(BeNil())
				}
			},
			Entry("Collabora shows it read-only while a session of it edits the file", "Collabora", "Collabora", lockedBy("Collabora"), appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, rpcv1beta1.Code_CODE_OK),
			Entry("the product is matched case-insensitively", "collabora", "Collabora", lockedBy("Collabora"), appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, rpcv1beta1.Code_CODE_OK),
			Entry("Collabora refuses it while no session edits the file", "Collabora", "Collabora", nil, appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, rpcv1beta1.Code_CODE_TOO_EARLY),
			Entry("Collabora refuses it locked by another app", "Collabora", "Collabora", lockedBy("OnlyOffice"), appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, rpcv1beta1.Code_CODE_TOO_EARLY),
			Entry("Collabora refuses it locked by a client that isn't an app", "Collabora", "Collabora", lockedBy(""), appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, rpcv1beta1.Code_CODE_TOO_EARLY),
			Entry("Collabora without an app name refuses it while no session edits the file", "Collabora", "", nil, appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, rpcv1beta1.Code_CODE_TOO_EARLY),
			Entry("OnlyOffice refuses it", "OnlyOffice", "OnlyOffice", lockedBy("OnlyOffice"), appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, rpcv1beta1.Code_CODE_TOO_EARLY),
			Entry("OnlyOffice refuses it in the secure view", "OnlyOffice", "OnlyOffice", lockedBy("OnlyOffice"), appproviderv1beta1.ViewMode_VIEW_MODE_VIEW_ONLY, rpcv1beta1.Code_CODE_TOO_EARLY),
			Entry("Microsoft refuses it", "Microsoft", "Microsoft", lockedBy("Microsoft"), appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, rpcv1beta1.Code_CODE_TOO_EARLY),
			Entry("an unknown product refuses it like Microsoft", "FakeOffice", "FakeOffice", lockedBy("FakeOffice"), appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, rpcv1beta1.Code_CODE_TOO_EARLY),
		)
		DescribeTable(
			"File in processing opened in Collabora",
			func(viewMode, expectedViewMode appproviderv1beta1.ViewMode, expectedPath string) {
				ctx := context.Background()
				nowTime := time.Now()

				cfg.Wopi.WopiSrc = "https://wopi.opencloud.test"
				cfg.Wopi.Secret = "my_supa_secret"
				cfg.App.Name = "Collabora"
				cfg.App.Product = "Collabora"

				myself := &userv1beta1.User{
					Id: &userv1beta1.UserId{
						Idp:      "myIdp",
						OpaqueId: "opaque001",
						Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
					},
					Username: "username",
				}

				req := &appproviderv1beta1.OpenInAppRequest{
					ResourceInfo: &providerv1beta1.ResourceInfo{
						Id: &providerv1beta1.ResourceId{
							StorageId: "myStorage",
							OpaqueId:  "storageOpaque001",
							SpaceId:   "SpaceA",
						},
						Path:   "/path/to/file.docx",
						Opaque: utils.AppendPlainToOpaque(nil, "status", "processing"),
						Lock:   lockedBy("Collabora"),
					},
					ViewMode:    viewMode,
					AccessToken: MintToken(myself, cfg.TokenManager.JWTSecret, nowTime),
				}

				gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
					Status: status.NewOK(ctx),
					User:   myself,
				}, nil)

				resp, err := srv.OpenInApp(ctx, req)
				Expect(err).To(Succeed())
				Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))

				appURL, err := url.Parse(resp.GetAppUrl().GetAppUrl())
				Expect(err).To(Succeed())
				Expect(appURL.Path).To(Equal(expectedPath))

				claims := &middleware.Claims{}
				_, err = jwt.ParseWithClaims(resp.GetAppUrl().GetFormParameters()["access_token"], claims, func(*jwt.Token) (any, error) {
					return []byte(cfg.Wopi.Secret), nil
				})
				Expect(err).To(Succeed())
				Expect(claims.WopiContext.ViewMode).To(Equal(expectedViewMode))
			},
			Entry("a request to edit it opens it read-only", appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE, appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, "/hosting/wopi/word/view"),
			Entry("a request to read it opens it read-only", appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, appproviderv1beta1.ViewMode_VIEW_MODE_READ_ONLY, "/hosting/wopi/word/view"),
			Entry("the secure view stays", appproviderv1beta1.ViewMode_VIEW_MODE_VIEW_ONLY, appproviderv1beta1.ViewMode_VIEW_MODE_VIEW_ONLY, "/hosting/wopi/word/view"),
		)

		It("Success with Wopi Proxy", func() {
			ctx := context.Background()
			nowTime := time.Now()

			cfg.Wopi.WopiSrc = "https://wopi.opencloud.test"
			cfg.Wopi.Secret = "my_supa_secret"
			cfg.Wopi.ProxyURL = "https://office.proxy.opencloud.test"
			cfg.Wopi.ProxySecret = "your_supa_secret"
			cfg.App.Name = "Microsoft"

			myself := &userv1beta1.User{
				Id: &userv1beta1.UserId{
					Idp:      "myIdp",
					OpaqueId: "opaque001",
					Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
				},
				Username: "username",
			}

			req := &appproviderv1beta1.OpenInAppRequest{
				ResourceInfo: &providerv1beta1.ResourceInfo{
					Id: &providerv1beta1.ResourceId{
						StorageId: "myStorage",
						OpaqueId:  "storageOpaque001",
						SpaceId:   "SpaceA",
					},
					Path: "/path/to/file.docx",
				},
				ViewMode:    appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE,
				AccessToken: MintToken(myself, cfg.TokenManager.JWTSecret, nowTime),
			}
			req.Opaque = utils.AppendPlainToOpaque(req.Opaque, "lang", "en")

			gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
				Status: status.NewOK(ctx),
				User:   myself,
			}, nil)

			resp, err := srv.OpenInApp(ctx, req)
			Expect(err).To(Succeed())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
			Expect(resp.GetAppUrl().GetMethod()).To(Equal("POST"))
			Expect(resp.GetAppUrl().GetAppUrl()).To(Equal("https://cloud.opencloud.test/hosting/wopi/word/edit?UI_LLCC=en-GB&WOPISrc=https%3A%2F%2Foffice.proxy.opencloud.test%2Fwopi%2Ffiles%2FeyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJ1IjoiaHR0cHM6Ly93b3BpLm9wZW5jbG91ZC50ZXN0L3dvcGkvZmlsZXMvIiwiZiI6IjJmNmVjMTg2OTZkZDEwMDgxMDY3NDliZDk0MTA2ZTVjZmFkNWMwOWUxNWRlN2I3NzA4OGQwMzg0M2U3MWI0M2UifQ.j873xu7TkqtIokSIQXW5y7-BRRrHgIURqAx4WY_zxTA"))
			Expect(resp.GetAppUrl().GetFormParameters()["access_token_ttl"]).To(Equal(strconv.FormatInt(nowTime.Add(5*time.Hour).Unix()*1000, 10)))
		})
		It("Fail with invalid app url", func() {
			ctx := context.Background()
			nowTime := time.Now()

			cfg.Wopi.WopiSrc = "htttps://wopi.opencloud.test"
			cfg.Wopi.Secret = "my_supa_secret"
			cfg.App.Name = "Microsoft"

			myself := &userv1beta1.User{
				Id: &userv1beta1.UserId{
					Idp:      "myIdp",
					OpaqueId: "opaque001",
					Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
				},
				Username: "username",
			}

			req := &appproviderv1beta1.OpenInAppRequest{
				ResourceInfo: &providerv1beta1.ResourceInfo{
					Id: &providerv1beta1.ResourceId{
						StorageId: "myStorage",
						OpaqueId:  "storageOpaque001",
						SpaceId:   "SpaceA",
					},
					Path: "/path/to/file.invalid",
				},
				ViewMode:    appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE,
				AccessToken: MintToken(myself, cfg.TokenManager.JWTSecret, nowTime),
			}
			req.Opaque = utils.AppendPlainToOpaque(req.Opaque, "lang", "en")

			gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
				Status: status.NewOK(ctx),
				User:   myself,
			}, nil)

			resp, err := srv.OpenInApp(ctx, req)
			Expect(err).To(Succeed())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_INVALID_ARGUMENT))
			Expect(resp.GetStatus().GetMessage()).To(Equal("OpenInApp: error parsing appUrl"))
		})
		It("Fail with invalid template id", func() {
			ctx := context.Background()
			nowTime := time.Now()

			cfg.Wopi.WopiSrc = "htttps://wopi.opencloud.test"
			cfg.Wopi.Secret = "my_supa_secret"
			cfg.App.Name = "Microsoft"

			myself := &userv1beta1.User{
				Id: &userv1beta1.UserId{
					Idp:      "myIdp",
					OpaqueId: "opaque001",
					Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
				},
				Username: "username",
			}

			req := &appproviderv1beta1.OpenInAppRequest{
				ResourceInfo: &providerv1beta1.ResourceInfo{
					Id: &providerv1beta1.ResourceId{
						StorageId: "myStorage",
						OpaqueId:  "storageOpaque001",
						SpaceId:   "SpaceA",
					},
					Path: "/path/to/file.docx",
				},
				ViewMode:    appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE,
				AccessToken: MintToken(myself, cfg.TokenManager.JWTSecret, nowTime),
			}
			req.Opaque = utils.AppendPlainToOpaque(req.Opaque, "lang", "en")
			req.Opaque = utils.AppendPlainToOpaque(req.Opaque, "template", "&file_id")

			gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
				Status: status.NewOK(ctx),
				User:   myself,
			}, nil)

			resp, err := srv.OpenInApp(ctx, req)
			Expect(err).To(Succeed())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_INVALID_ARGUMENT))
			Expect(resp.GetStatus().GetMessage()).To(Equal("OpenInApp: error parsing templateID"))
		})
		It("Success with valid template id", func() {
			ctx := context.Background()
			nowTime := time.Now()

			cfg.Wopi.WopiSrc = "htttps://wopi.opencloud.test"
			cfg.Wopi.Secret = "my_supa_secret"
			cfg.App.Name = "OnlyOffice"
			cfg.App.Product = "OnlyOffice"

			myself := &userv1beta1.User{
				Id: &userv1beta1.UserId{
					Idp:      "myIdp",
					OpaqueId: "opaque001",
					Type:     userv1beta1.UserType_USER_TYPE_PRIMARY,
				},
				Username: "username",
			}

			req := &appproviderv1beta1.OpenInAppRequest{
				ResourceInfo: &providerv1beta1.ResourceInfo{
					Id: &providerv1beta1.ResourceId{
						StorageId: "myStorage",
						OpaqueId:  "storageOpaque001",
						SpaceId:   "SpaceA",
					},
					Path: "/path/to/file.docx",
				},
				ViewMode:    appproviderv1beta1.ViewMode_VIEW_MODE_READ_WRITE,
				AccessToken: MintToken(myself, cfg.TokenManager.JWTSecret, nowTime),
			}
			req.Opaque = utils.AppendPlainToOpaque(req.Opaque, "lang", "en")
			req.Opaque = utils.AppendPlainToOpaque(req.Opaque, "template", "prodiderID$spaceID!opaqueID")

			gatewayClient.On("WhoAmI", mock.Anything, mock.Anything).Times(1).Return(&gatewayv1beta1.WhoAmIResponse{
				Status: status.NewOK(ctx),
				User:   myself,
			}, nil)

			resp, err := srv.OpenInApp(ctx, req)
			Expect(err).To(Succeed())
			Expect(resp.GetStatus().GetCode()).To(Equal(rpcv1beta1.Code_CODE_OK))
			Expect(resp.GetAppUrl().GetMethod()).To(Equal("POST"))
			Expect(resp.GetAppUrl().GetAppUrl()).To(Equal("https://cloud.opencloud.test/hosting/wopi/word/edit?WOPISrc=htttps%3A%2F%2Fwopi.opencloud.test%2Fwopi%2Ffiles%2F2f6ec18696dd1008106749bd94106e5cfad5c09e15de7b77088d03843e71b43e&ui=en-GB"))
			Expect(resp.GetAppUrl().GetFormParameters()["access_token_ttl"]).To(Equal(strconv.FormatInt(nowTime.Add(5*time.Hour).Unix()*1000, 10)))
		})
	})
})
