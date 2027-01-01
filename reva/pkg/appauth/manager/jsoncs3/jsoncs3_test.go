package jsoncs3_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/alexedwards/argon2id"
	apppb "github.com/cs3org/go-cs3apis/cs3/auth/applications/v1beta1"
	authpb "github.com/cs3org/go-cs3apis/cs3/auth/provider/v1beta1"
	typespb "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/mock"

	user "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	"github.com/opencloud-eu/opencloud/pkg/crypto"
	"github.com/opencloud-eu/opencloud/reva/pkg/appauth"
	"github.com/opencloud-eu/opencloud/reva/pkg/appauth/manager/jsoncs3"
	"github.com/opencloud-eu/opencloud/reva/pkg/auth/scope"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/metadata"
	mdMock "github.com/opencloud-eu/opencloud/reva/pkg/storage/utils/metadata/mocks"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

const (
	testUsername = "Testuser"
	testUserID   = "test-user-id"
	testUserIDP  = "test-user-idp"
)

var _ = Describe("Jsoncs3", func() {
	Describe("New", func() {
		var (
			config = map[string]any{
				"provider_addr":       "eu.opencloud.api.storage-system",
				"service_user_id":     "service-user-id",
				"service_user_idp":    "service-user-idp",
				"machine_auth_apikey": "machineauthpw",
			}
		)
		It("Works with a valid config", func() {
			m, err := jsoncs3.New(config)
			Expect(err).ToNot(HaveOccurred())
			Expect(m).ToNot(BeNil())
		})
		It("Fails with an incomplete config", func() {
			m, err := jsoncs3.New(map[string]any{})
			Expect(err).To(HaveOccurred())
			Expect(m).To(BeNil())
		})
	})
	Describe("When configured", func() {
		var (
			ctx     context.Context
			manager appauth.Manager
			md      *mdMock.Storage
			scopes  map[string]*authpb.Scope
			err     error
		)

		BeforeEach(func() {
			var gen jsoncs3.PasswordGenerator
			gen, err = jsoncs3.NewDicewareGenerator(map[string]any{
				"number_of_words": 3,
			})
			Expect(err).ToNot(HaveOccurred())

			md = mdMock.NewStorage(GinkgoT())
			md.EXPECT().Init(mock.Anything, "jsoncs3-appauth-data").Return(nil).Once()
			manager, err = jsoncs3.NewWithOptions(md, gen, 5*time.Minute, 5)
			Expect(err).ToNot(HaveOccurred())
			Expect(manager).ToNot(BeNil())

			scopes, err = scope.AddOwnerScope(map[string]*authpb.Scope{})
			Expect(err).ToNot(HaveOccurred())

			ctx = ctxpkg.ContextSetUser(
				context.Background(),
				&user.User{
					Username: testUsername,
					Id: &user.UserId{
						OpaqueId: testUserID,
						Idp:      testUserIDP,
					},
				})
		})
		Describe("Initialization", func() {
			It("is only done once on the first request", func() {
				md.EXPECT().Download(mock.Anything, mock.Anything).Return(nil, errtypes.NotFound("unit test"))
				md.EXPECT().Upload(mock.Anything, mock.Anything).Return(nil, nil)
				_, err = manager.GenerateAppPassword(ctx, scopes, "testing", nil)
				Expect(err).ToNot(HaveOccurred())

				// subsequent calls don't re-initialize the storage
				_, err = manager.GenerateAppPassword(ctx, scopes, "testing", nil)
				Expect(err).ToNot(HaveOccurred())
			})
		})
		Describe("GenerateAppPassword", func() {
			When("The user does not have any app passwords", func() {
				BeforeEach(func() {
					md.EXPECT().Download(mock.Anything, mock.Anything).Return(nil, errtypes.NotFound("unit test")).Once()
				})
				It("adds a new password and returns a valid response", func() {
					md.On("Upload",
						mock.Anything,
						mock.MatchedBy(func(req metadata.UploadRequest) bool {
							return req.Path == testUserID+".json"
						}),
					).Return(nil, nil)
					apppw, err := manager.GenerateAppPassword(ctx, scopes, "testing", nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(apppw.Password).ToNot(BeEmpty())
					Expect(len(strings.Split(apppw.Password, " "))).To(Equal(3))
				})
			})
			When("The user already has app passwords", func() {
				var (
					existingAppPw = map[string]*apppb.AppPassword{
						"existing-id": {
							Password: "hash",
						},
					}
					content []byte
				)
				var uploadedPw map[string]*apppb.AppPassword
				BeforeEach(func() {
					uploadedPw = map[string]*apppb.AppPassword{}
					content, err = json.Marshal(existingAppPw)
					Expect(err).ToNot(HaveOccurred())
					dlRes := metadata.DownloadResponse{
						Content: content,
						Etag:    "1",
					}
					md.EXPECT().Download(mock.Anything, mock.Anything).Return(&dlRes, nil).Once()
				})
				It("adds a new app password and returns a valid response", func() {
					md.EXPECT().Upload(
						mock.Anything,
						mock.MatchedBy(func(req metadata.UploadRequest) bool {
							if req.Path != testUserID+".json" {
								return false
							}
							err := json.Unmarshal(req.Content, &uploadedPw)
							return err == nil
						}),
					).Return(nil, nil).Once()
					apppw, err := manager.GenerateAppPassword(ctx, scopes, "testing", nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(len(uploadedPw)).To(Equal(2))
					_, ok := uploadedPw["existing-id"]
					Expect(ok).To(BeTrue())
					Expect(apppw.Password).ToNot(BeEmpty())
					Expect(len(strings.Split(apppw.Password, " "))).To(Equal(3))
				})
				It("hashes the password with the fixed argon2 parameters", func() {
					md.EXPECT().Upload(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, req metadata.UploadRequest) (*metadata.UploadResponse, error) {
						return &metadata.UploadResponse{}, json.Unmarshal(req.Content, &uploadedPw)
					}).Once()
					apppw, err := manager.GenerateAppPassword(ctx, scopes, "testing", nil)
					Expect(err).ToNot(HaveOccurred())
					delete(uploadedPw, "existing-id")
					Expect(uploadedPw).To(HaveLen(1))
					for _, stored := range uploadedPw {
						match, params, err := argon2id.CheckHash(apppw.Password, stored.Password)
						Expect(err).ToNot(HaveOccurred())
						Expect(match).To(BeTrue())
						Expect(params).To(Equal(crypto.Argon2Params))
					}
				})
				It("retries when the etag on the app password changed", func() {
					dlRes := metadata.DownloadResponse{
						Content: content,
						Etag:    "2",
					}
					md.EXPECT().Download(mock.Anything, mock.Anything).Return(&dlRes, nil).Once()
					md.EXPECT().Upload(
						mock.Anything,
						mock.MatchedBy(func(req metadata.UploadRequest) bool {
							if req.Path != testUserID+".json" {
								return false
							}
							if req.IfMatchEtag != "1" {
								return false
							}
							err := json.Unmarshal(req.Content, &uploadedPw)
							return err == nil
						}),
					).Return(nil, errtypes.Aborted("etag mismatch")).Once()
					md.EXPECT().Upload(
						mock.Anything,
						mock.MatchedBy(func(req metadata.UploadRequest) bool {
							if req.Path != testUserID+".json" {
								return false
							}
							if req.IfMatchEtag != "2" {
								return false
							}
							err := json.Unmarshal(req.Content, &uploadedPw)
							return err == nil
						}),
					).Return(nil, nil).Once()
					apppw, err := manager.GenerateAppPassword(ctx, scopes, "testing", nil)
					Expect(err).ToNot(HaveOccurred())
					Expect(len(uploadedPw)).To(Equal(2))
					_, ok := uploadedPw["existing-id"]
					Expect(ok).To(BeTrue())
					Expect(apppw.Password).ToNot(BeEmpty())
					Expect(len(strings.Split(apppw.Password, " "))).To(Equal(3))
				})
				It("retries 5 times at maximum when the etag changes", func() {
					dlRes := metadata.DownloadResponse{
						Content: content,
						Etag:    "1",
					}
					md.EXPECT().Download(mock.Anything, mock.Anything).Return(&dlRes, nil).Times(4)
					md.EXPECT().Upload(
						mock.Anything,
						mock.MatchedBy(func(req metadata.UploadRequest) bool {
							if req.Path != testUserID+".json" {
								return false
							}
							if req.IfMatchEtag != "1" {
								return false
							}
							err := json.Unmarshal(req.Content, &uploadedPw)
							return err == nil
						}),
					).Return(nil, errtypes.Aborted("etag mismatch")).Times(5)
					apppw, err := manager.GenerateAppPassword(ctx, scopes, "testing", nil)
					Expect(err).To(HaveOccurred())
					Expect(len(uploadedPw)).To(Equal(2))
					_, ok := uploadedPw["existing-id"]
					Expect(ok).To(BeTrue())
					Expect(apppw).To(BeNil())
				})
			})
		})
		Describe("GetAppPassword", func() {
			var (
				existingAppPw = map[string]*apppb.AppPassword{}
				uploadedPw    = map[string]*apppb.AppPassword{}
				content       []byte
				dlRes         *metadata.DownloadResponse
			)
			BeforeEach(func() {
				hash, err := argon2id.CreateHash("password", argon2id.DefaultParams)
				Expect(err).ToNot(HaveOccurred())
				existingAppPw["existing-id"] = &apppb.AppPassword{
					Password: hash,
					Utime:    utils.TSNow(),
				}

				content, err = json.Marshal(existingAppPw)
				Expect(err).ToNot(HaveOccurred())
				dlRes = &metadata.DownloadResponse{
					Content: content,
				}

				md.EXPECT().Download(mock.Anything, mock.Anything).Return(dlRes, nil)
			})
			It("Succeeds when the password matches", func() {
				_, err = manager.GetAppPassword(ctx, &user.UserId{OpaqueId: "userid"}, "password")
				Expect(err).ToNot(HaveOccurred())
			})
			It("Succeeds fails when the password does not match", func() {
				_, err = manager.GetAppPassword(ctx, &user.UserId{OpaqueId: "userid"}, "wrong password")
				Expect(err).Should(MatchError(errtypes.NotFound("password not found")))
			})
			It("Only uploads when the last utime update was more that 5 minute ago", func() {
				utime := time.Now().Add(-6 * time.Minute)
				existingAppPw["existing-id"].Utime = utils.TimeToTS(utime)
				content, err = json.Marshal(existingAppPw)
				dlRes.Content = content
				md.EXPECT().Upload(
					mock.Anything,
					mock.MatchedBy(func(req metadata.UploadRequest) bool {
						err := json.Unmarshal(req.Content, &uploadedPw)
						return err == nil
					}),
				).Return(nil, nil)
				pw, err := manager.GetAppPassword(ctx, &user.UserId{OpaqueId: "userid"}, "password")
				updatedUTime := utils.TSToTime(pw.Utime)
				Expect(updatedUTime.Sub(utime)).To(BeNumerically(">", 5*time.Minute))
				Expect(err).ToNot(HaveOccurred())
			})
		})
		Describe("AuthCache", func() {
			var (
				existingAppPw map[string]*apppb.AppPassword
				content       []byte
			)
			BeforeEach(func() {
				existingAppPw = map[string]*apppb.AppPassword{}
				hash, err := argon2id.CreateHash("password", argon2id.DefaultParams)
				Expect(err).ToNot(HaveOccurred())
				existingAppPw["existing-id"] = &apppb.AppPassword{
					Password: hash,
					Utime:    utils.TSNow(),
				}
				content, err = json.Marshal(existingAppPw)
				Expect(err).ToNot(HaveOccurred())
			})

			It("validates a cached result against storage", func() {
				dlRes := &metadata.DownloadResponse{Content: content}
				md.EXPECT().Download(mock.Anything, mock.Anything).Return(dlRes, nil).Times(2)

				_, err = manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "password")
				Expect(err).ToNot(HaveOccurred())

				pw, err := manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "password")
				Expect(err).ToNot(HaveOccurred())
				Expect(pw.Password).To(Equal("existing-id"))

				md.AssertNumberOfCalls(GinkgoT(), "Download", 2)
			})

			It("keeps the cached token ID independent of the returned password", func() {
				dlRes := &metadata.DownloadResponse{Content: content}
				md.EXPECT().Download(mock.Anything, mock.Anything).Return(dlRes, nil).Times(2)
				userID := &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}

				pw, err := manager.GetAppPassword(ctx, userID, "password")
				Expect(err).NotTo(HaveOccurred())
				Expect(pw.Password).To(Equal("existing-id"))
				pw.Password = ""

				pw, err = manager.GetAppPassword(ctx, userID, "password")
				Expect(err).NotTo(HaveOccurred())
				Expect(pw.Password).To(Equal("existing-id"))
			})

			It("Removes the cached result when the password is invalidated", func() {
				dlRes := &metadata.DownloadResponse{Content: content}
				md.EXPECT().Download(mock.Anything, mock.Anything).Return(dlRes, nil).Times(3)
				md.EXPECT().Upload(
					mock.Anything,
					mock.MatchedBy(func(req metadata.UploadRequest) bool {
						var passwords map[string]*apppb.AppPassword
						if err := json.Unmarshal(req.Content, &passwords); err != nil {
							return false
						}
						dlRes.Content = req.Content
						return len(passwords) == 0
					}),
				).Return(nil, nil).Once()

				_, err = manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "password")
				Expect(err).ToNot(HaveOccurred())

				err = manager.InvalidateAppPassword(ctx, "password")
				Expect(err).ToNot(HaveOccurred())

				_, err = manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "password")
				Expect(err).Should(MatchError(errtypes.NotFound("password not found")))
			})

			It("Removes the cached result when the password is invalidated by id", func() {
				dlRes := &metadata.DownloadResponse{Content: content}
				md.EXPECT().Download(mock.Anything, mock.Anything).Return(dlRes, nil).Times(3)
				md.EXPECT().Upload(
					mock.Anything,
					mock.MatchedBy(func(req metadata.UploadRequest) bool {
						var passwords map[string]*apppb.AppPassword
						if err := json.Unmarshal(req.Content, &passwords); err != nil {
							return false
						}
						dlRes.Content = req.Content
						return len(passwords) == 0
					}),
				).Return(nil, nil).Once()

				_, err = manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "password")
				Expect(err).ToNot(HaveOccurred())

				err = manager.InvalidateAppPassword(ctx, "existing-id")
				Expect(err).ToNot(HaveOccurred())

				_, err = manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "password")
				Expect(err).Should(MatchError(errtypes.NotFound("password not found")))
			})

			It("Rejects an expired token that is still cached", func() {
				existingAppPw["existing-id"].Expiration = utils.TimeToTS(time.Now().Add(time.Second))
				content, err = json.Marshal(existingAppPw)
				Expect(err).ToNot(HaveOccurred())
				dlRes := &metadata.DownloadResponse{Content: content}
				md.EXPECT().Download(mock.Anything, mock.Anything).Return(dlRes, nil).Times(2)

				_, err = manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "password")
				Expect(err).ToNot(HaveOccurred())

				time.Sleep(2500 * time.Millisecond)

				_, err = manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "password")
				Expect(err).Should(MatchError(errtypes.NotFound("password not found")))
			})
		})
		Describe("Expired app passwords", func() {
			var (
				passwords  map[string]*apppb.AppPassword
				uploadedPw map[string]*apppb.AppPassword
				// cheap parameters, the tests hash many passwords
				params = &argon2id.Params{Memory: 64, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}
			)
			hashFor := func(password string) string {
				hash, err := argon2id.CreateHash(password, params)
				Expect(err).ToNot(HaveOccurred())
				return hash
			}
			expired := func() *typespb.Timestamp { return utils.TimeToTS(time.Now().Add(-time.Hour)) }
			stored := func() {
				content, err := json.Marshal(passwords)
				Expect(err).ToNot(HaveOccurred())
				md.EXPECT().Download(mock.Anything, mock.Anything).Return(&metadata.DownloadResponse{Content: content}, nil)
			}
			expectUpload := func() {
				md.EXPECT().Upload(
					mock.Anything,
					mock.MatchedBy(func(req metadata.UploadRequest) bool {
						uploadedPw = map[string]*apppb.AppPassword{}
						return req.Path == testUserID+".json" && json.Unmarshal(req.Content, &uploadedPw) == nil
					}),
				).Return(nil, nil).Once()
			}
			BeforeEach(func() {
				uploadedPw = nil
				passwords = map[string]*apppb.AppPassword{
					"valid-id":   {Password: hashFor("valid"), Utime: utils.TSNow(), Expiration: utils.TimeToTS(time.Now().Add(time.Hour))},
					"forever-id": {Password: hashFor("forever"), Utime: utils.TSNow()},
				}
			})

			It("are skipped when looking up an app password", func() {
				// The same password as the valid one: if an expired app password
				// was compared first, it would match and the lookup would fail.
				for i := range 50 {
					passwords[fmt.Sprintf("expired-id-%d", i)] = &apppb.AppPassword{Password: hashFor("valid"), Utime: utils.TSNow(), Expiration: expired()}
				}
				stored()
				pw, err := manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "valid")
				Expect(err).ToNot(HaveOccurred())
				Expect(pw.Password).To(Equal("valid-id"))
			})
			It("are not accepted", func() {
				passwords["expired-id"] = &apppb.AppPassword{Password: hashFor("expired"), Utime: utils.TSNow(), Expiration: expired()}
				stored()
				_, err := manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "expired")
				Expect(err).To(MatchError(errtypes.NotFound("password not found")))
			})
			It("are removed when the last use of an app password is written", func() {
				passwords["valid-id"].Utime = utils.TimeToTS(time.Now().Add(-time.Hour))
				passwords["expired-id"] = &apppb.AppPassword{Password: hashFor("expired"), Utime: utils.TSNow(), Expiration: expired()}
				stored()
				expectUpload()
				_, err := manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "valid")
				Expect(err).ToNot(HaveOccurred())
				Expect(uploadedPw).To(HaveLen(2))
				Expect(uploadedPw).To(HaveKey("valid-id"))
				Expect(uploadedPw).To(HaveKey("forever-id"))
			})
			It("are kept when nothing else is written", func() {
				passwords["expired-id"] = &apppb.AppPassword{Password: hashFor("expired"), Utime: utils.TSNow(), Expiration: expired()}
				stored()
				// no upload expected
				_, err := manager.GetAppPassword(ctx, &user.UserId{OpaqueId: testUserID, Idp: testUserIDP}, "valid")
				Expect(err).ToNot(HaveOccurred())
			})
			It("are removed when an app password is created", func() {
				passwords["expired-id"] = &apppb.AppPassword{Password: hashFor("expired"), Utime: utils.TSNow(), Expiration: expired()}
				stored()
				expectUpload()
				_, err := manager.GenerateAppPassword(ctx, scopes, "new", utils.TimeToTS(time.Now().Add(time.Hour)))
				Expect(err).ToNot(HaveOccurred())
				Expect(uploadedPw).To(HaveLen(3))
				Expect(uploadedPw).ToNot(HaveKey("expired-id"))
			})
			It("are removed when an app password is invalidated", func() {
				passwords["expired-id"] = &apppb.AppPassword{Password: hashFor("expired"), Utime: utils.TSNow(), Expiration: expired()}
				stored()
				expectUpload()
				Expect(manager.InvalidateAppPassword(ctx, "forever-id")).To(Succeed())
				Expect(uploadedPw).To(HaveLen(1))
				Expect(uploadedPw).To(HaveKey("valid-id"))
			})
			It("are not listed", func() {
				passwords["expired-id"] = &apppb.AppPassword{Password: hashFor("expired"), Utime: utils.TSNow(), Expiration: expired()}
				stored()
				// no upload expected
				res, err := manager.ListAppPasswords(ctx)
				Expect(err).ToNot(HaveOccurred())
				ids := []string{}
				for _, pw := range res {
					ids = append(ids, pw.GetPassword())
				}
				Expect(ids).To(ConsistOf("valid-id", "forever-id"))
			})
			It("can't be created", func() {
				_, err := manager.GenerateAppPassword(ctx, scopes, "new", expired())
				Expect(err).To(MatchError(errtypes.BadRequest("the expiration of an app password must be in the future")))
			})
		})
		Describe("ListAppPasswords", func() {
			var existingAppPw = map[string]*apppb.AppPassword{
				"existing-id": {
					Password: "hash",
				},
			}
			BeforeEach(func() {
				content, err := json.Marshal(existingAppPw)
				Expect(err).ToNot(HaveOccurred())
				dlRes := metadata.DownloadResponse{
					Content: content,
				}

				md.EXPECT().Download(mock.Anything, mock.Anything).Return(&dlRes, nil)
			})
			It("Returns the user's apppassword", func() {
				res, err := manager.ListAppPasswords(ctx)
				Expect(err).ToNot(HaveOccurred())
				Expect(len(res)).To(Equal(1))

			})
		})
		Describe("InvalidateAppPassword", func() {
			var appPasswords = map[string]*apppb.AppPassword{}
			var hash2 string
			BeforeEach(func() {
				hash1, err := argon2id.CreateHash("password1", argon2id.DefaultParams)
				Expect(err).ToNot(HaveOccurred())
				hash2, err = argon2id.CreateHash("password2", argon2id.DefaultParams)
				Expect(err).ToNot(HaveOccurred())
				appPasswords["id1"] = &apppb.AppPassword{
					Password: hash1,
				}
				appPasswords["id2"] = &apppb.AppPassword{
					Password: hash2,
				}
				content, err := json.Marshal(appPasswords)
				Expect(err).ToNot(HaveOccurred())
				dlRes := metadata.DownloadResponse{
					Content: content,
				}
				md.EXPECT().Download(mock.Anything, mock.Anything).Return(&dlRes, nil)
			})

			It("Returns an error when the password does not match any password in the store", func() {
				err := manager.InvalidateAppPassword(ctx, "test")
				Expect(err).To(MatchError(errtypes.NotFound("password not found")))
			})
			It("Removes the requested password from the store", func() {
				var uploadedPw map[string]*apppb.AppPassword
				md.EXPECT().Upload(
					mock.Anything,
					mock.MatchedBy(func(req metadata.UploadRequest) bool {
						if req.Path != testUserID+".json" {
							return false
						}
						err := json.Unmarshal(req.Content, &uploadedPw)
						return err == nil
					}),
				).Return(nil, nil)
				err := manager.InvalidateAppPassword(ctx, "password2")
				Expect(err).ToNot(HaveOccurred())
				Expect(len(uploadedPw)).To(Equal(1))

				_, ok := uploadedPw["id1"]
				Expect(ok).To(BeTrue())

				_, ok = uploadedPw["id2"]
				Expect(ok).To(BeFalse())
			})
			It("Removes the requested password from the store when using the password hash", func() {
				var uploadedPw map[string]*apppb.AppPassword
				md.EXPECT().Upload(
					mock.Anything,
					mock.MatchedBy(func(req metadata.UploadRequest) bool {
						if req.Path != testUserID+".json" {
							return false
						}
						err := json.Unmarshal(req.Content, &uploadedPw)
						return err == nil
					}),
				).Return(nil, nil)
				err := manager.InvalidateAppPassword(ctx, "id2")
				Expect(err).ToNot(HaveOccurred())
				Expect(len(uploadedPw)).To(Equal(1))

				_, ok := uploadedPw["id1"]
				Expect(ok).To(BeTrue())

				_, ok = uploadedPw["id2"]
				Expect(ok).To(BeFalse())
			})
		})
	})
	Describe("Multiple manager instances", func() {
		It("rejects a cached password invalidated by another instance", func() {
			ctx := ctxpkg.ContextSetUser(context.Background(), &user.User{
				Username: testUsername,
				Id: &user.UserId{
					OpaqueId: testUserID,
					Idp:      testUserIDP,
				},
			})

			storageDir := GinkgoT().TempDir()
			storageA, err := metadata.NewDiskStorage(storageDir)
			Expect(err).NotTo(HaveOccurred())
			storageB, err := metadata.NewDiskStorage(storageDir)
			Expect(err).NotTo(HaveOccurred())

			generator, err := jsoncs3.NewRandGenerator(map[string]any{"token_strength": 11})
			Expect(err).NotTo(HaveOccurred())
			managerA, err := jsoncs3.NewWithOptions(storageA, generator, 5*time.Minute, 5)
			Expect(err).NotTo(HaveOccurred())
			managerB, err := jsoncs3.NewWithOptions(storageB, generator, 5*time.Minute, 5)
			Expect(err).NotTo(HaveOccurred())

			appPassword, err := managerA.GenerateAppPassword(ctx, nil, "testing", nil)
			Expect(err).NotTo(HaveOccurred())
			_, err = managerA.GetAppPassword(ctx, ctxpkg.ContextMustGetUser(ctx).GetId(), appPassword.Password)
			Expect(err).NotTo(HaveOccurred())

			Expect(managerB.InvalidateAppPassword(ctx, appPassword.Password)).To(Succeed())

			_, err = managerA.GetAppPassword(ctx, ctxpkg.ContextMustGetUser(ctx).GetId(), appPassword.Password)
			Expect(err).To(MatchError(errtypes.NotFound("password not found")))
		})
	})
})
