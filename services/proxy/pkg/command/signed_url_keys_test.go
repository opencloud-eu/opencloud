package command

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/go-micro/plugins/v4/registry/memory"
	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
	"github.com/opencloud-eu/reva/v3/pkg/signedurl"
	"github.com/stretchr/testify/require"
	"go-micro.dev/v4/registry"
	"go-micro.dev/v4/selector"
)

// frontendWithKeys serves the public keys of signer, like ocdav does.
func frontendWithKeys(t *testing.T, signer *signedurl.JWTSignedURL, paths *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*paths = append(*paths, r.URL.Path)
		keys, err := signer.PublicKeys()
		require.NoError(t, err)
		body, err := signedurl.MarshalJWKS(keys)
		require.NoError(t, err)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newKeysRouter(t *testing.T, reg registry.Registry, routes ...config.Route) router.Router {
	t.Helper()
	// a registry of its own, see datagateway_audit_test.go
	rt, err := router.New(selector.NewSelector(selector.Registry(reg)), nil,
		[]config.Policy{{Name: "default", Routes: routes}}, log.NopLogger())
	require.NoError(t, err)
	return rt
}

func verifyWithFetchedKeys(t *testing.T, signer *signedurl.JWTSignedURL, rt router.Router) {
	t.Helper()
	resolver := signedurl.NewJWKSResolver(signedURLKeysFetcher(rt, http.DefaultTransport), time.Hour)
	verifier, err := signedurl.NewJWTSignedURL(signedurl.WithKeyResolver(resolver.Resolve, 0))
	require.NoError(t, err)

	signedURL, err := signer.Sign("https://cloud.example.test/remote.php/dav/files/admin/file.txt", "user-id", 30*time.Minute)
	require.NoError(t, err)
	sub, err := verifier.Verify(signedURL)
	require.NoError(t, err)
	require.Equal(t, "user-id", sub)

	_, err = verifier.Sign("https://cloud.example.test/remote.php/dav/files/admin/file.txt", "user-id", 30*time.Minute)
	require.Error(t, err, "the proxy must not be able to sign urls")
}

func TestSignedURLKeysFromStaticBackend(t *testing.T) {
	signer, err := signedurl.NewJWTSignedURL(signedurl.WithDerivedKeys("jwt-secret", 0))
	require.NoError(t, err)
	var paths []string
	frontend := frontendWithKeys(t, signer, &paths)

	rt := newKeysRouter(t, memory.NewRegistry(),
		config.Route{Endpoint: "/", Backend: "http://web.invalid"},
		config.Route{Endpoint: "/remote.php/", Backend: frontend.URL + "/prefix"},
	)
	verifyWithFetchedKeys(t, signer, rt)
	require.Equal(t, []string{"/prefix" + signedurl.JWKSPath}, paths)
}

func TestSignedURLKeysFromRegisteredService(t *testing.T) {
	signer, err := signedurl.NewJWTSignedURL(signedurl.WithDerivedKeys("jwt-secret", 0))
	require.NoError(t, err)
	var paths []string
	frontend := frontendWithKeys(t, signer, &paths)

	reg := memory.NewRegistry()
	u, err := url.Parse(frontend.URL)
	require.NoError(t, err)
	require.NoError(t, reg.Register(&registry.Service{
		Name:  "eu.opencloud.web.frontend",
		Nodes: []*registry.Node{{Id: "frontend-1", Address: u.Host, Metadata: map[string]string{"protocol": "http"}}},
	}))
	rt := newKeysRouter(t, reg, config.Route{Endpoint: "/remote.php/", Service: "eu.opencloud.web.frontend"})
	verifyWithFetchedKeys(t, signer, rt)
	require.Equal(t, []string{signedurl.JWKSPath}, paths)
}

func TestSignedURLKeysWithoutBackend(t *testing.T) {
	// the service is not registered
	rt := newKeysRouter(t, memory.NewRegistry(), config.Route{Endpoint: "/remote.php/", Service: "eu.opencloud.web.frontend"})
	_, err := signedURLKeysFetcher(rt, http.DefaultTransport)(context.Background())
	require.Error(t, err)

	// no route for WebDAV
	rt = newKeysRouter(t, memory.NewRegistry(), config.Route{Endpoint: "/ocs/", Backend: "http://ocs.invalid"})
	_, err = signedURLKeysFetcher(rt, http.DefaultTransport)(context.Background())
	require.Error(t, err)
}
