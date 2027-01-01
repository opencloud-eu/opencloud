package command

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// issuerTransport keeps the provider credential out of unrelated requests,
// including requests for signing keys hosted on another HTTPS origin.
type issuerTransport struct {
	issuer                 *url.URL
	regular, authenticated *http.Transport
}

func issuerPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	return "443"
}

func (t *issuerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.User != nil {
		return nil, errors.New("issuer client authentication requires HTTPS endpoints without URL credentials")
	}
	if !strings.EqualFold(r.URL.Hostname(), t.issuer.Hostname()) || issuerPort(r.URL) != issuerPort(t.issuer) {
		if r.Header.Get("Authorization") != "" {
			return nil, errors.New("issuer client authentication refuses to send a user token to a different origin")
		}
		return t.regular.RoundTrip(r)
	}
	return t.authenticated.RoundTrip(r)
}

func newIssuerHTTPClient(issuer string, insecure bool, certFile, keyFile string) (*http.Client, error) {
	base := &http.Transport{
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure}, //nolint:gosec // Existing explicit administrator setting.
		DisableKeepAlives: true,
		Proxy:             http.ProxyFromEnvironment,
	}
	client := &http.Client{Transport: base, Timeout: 10 * time.Second}
	if certFile == "" && keyFile == "" {
		return client, nil
	}
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || insecure || certFile == "" || keyFile == "" {
		return nil, errors.New("issuer client authentication requires a verified HTTPS issuer and both certificate and key files")
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, errors.New("could not load the issuer client certificate and key")
	}
	auth := base.Clone()
	auth.TLSClientConfig.Certificates = []tls.Certificate{pair}
	auth.Proxy = func(req *http.Request) (*url.URL, error) {
		proxy, err := base.Proxy(req)
		// Go's HTTPS proxy handshake shares the transport's client TLS configuration.
		if proxy != nil && proxy.Scheme == "https" {
			return nil, errors.New("an HTTPS proxy cannot share the issuer client certificate")
		}
		return proxy, err
	}
	client.Transport = &issuerTransport{issuer: u, regular: base, authenticated: auth}
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return client, nil
}
