package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"strings"

	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
	"github.com/opencloud-eu/reva/v3/pkg/signedurl"
)

const (
	// signedURLKeysRoute is a path that is routed to the service that signs the
	// download URLs (ocdav in the frontend): signed URLs point to WebDAV paths.
	signedURLKeysRoute = "/remote.php/dav/files/"
	// maxSignedURLKeysSize limits the size of the key set we read.
	maxSignedURLKeysSize = 64 << 10
)

// signedURLKeysFetcher returns a function that fetches the public keys of the signed
// URLs from the backend that the proxy routes WebDAV requests to, however the routes
// resolve their backends. The proxy only gets public keys: it can verify signed URLs,
// but not sign any.
func signedURLKeysFetcher(rt router.Router, transport http.RoundTripper) func(ctx context.Context) ([]byte, error) {
	client := &http.Client{Transport: transport}
	return func(ctx context.Context) ([]byte, error) {
		keysURL, err := signedURLKeysURL(ctx, rt)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, keysURL, nil)
		if err != nil {
			return nil, err
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("unexpected status %d from %s", res.StatusCode, keysURL)
		}
		return io.ReadAll(io.LimitReader(res.Body, maxSignedURLKeysSize))
	}
}

// signedURLKeysURL resolves the url of the key set by routing a WebDAV request
// without a user, as the router does for the signed URLs themselves.
func signedURLKeysURL(ctx context.Context, rt router.Router) (string, error) {
	in, err := http.NewRequestWithContext(ctx, http.MethodGet, signedURLKeysRoute, nil)
	if err != nil {
		return "", err
	}
	ri, ok := rt.Route(in)
	if !ok || ri.Rewrite() == nil {
		return "", errors.New("no route to the service that signs urls")
	}
	pr := &httputil.ProxyRequest{In: in, Out: in.Clone(ctx)}
	ri.Rewrite()(pr)
	if pr.Out.URL.Host == "" {
		return "", errors.New("could not resolve the service that signs urls")
	}
	u := *pr.Out.URL
	// keep a path prefix of the backend, replace the routed path
	u.Path = strings.TrimSuffix(u.Path, signedURLKeysRoute) + signedurl.JWKSPath
	u.RawPath = ""
	u.RawQuery = ""
	return u.String(), nil
}
