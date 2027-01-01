package command

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func issuerTestPair(t *testing.T) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "client.pem"), filepath.Join(dir, "key.pem")
	public := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certFile, public, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: data}), 0600); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(public)
	return certFile, keyFile, roots
}

func TestIssuerCredentialScope(t *testing.T) {
	certFile, keyFile, roots := issuerTestPair(t)
	observer := func(mode tls.ClientAuthType, handler http.HandlerFunc) *httptest.Server {
		s := httptest.NewUnstartedServer(handler)
		s.TLS = &tls.Config{MinVersion: tls.VersionTLS12, ClientAuth: mode, ClientCAs: roots}
		s.StartTLS()
		t.Cleanup(s.Close)
		return s
	}
	other := observer(tls.RequestClientCert, func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) != 0 {
			t.Error("unrelated origin received issuer certificate")
		}
		w.WriteHeader(204)
	})
	issuer := observer(tls.RequireAndVerifyClientCert, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL, 302)
			return
		}
		w.WriteHeader(204)
	})
	client, err := newIssuerHTTPClient(issuer.URL, false, certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := client.Get(issuer.URL); err == nil {
		resp.Body.Close()
		t.Fatal("accepted untrusted provider")
	}
	transport := client.Transport.(*issuerTransport)
	serverRoots := x509.NewCertPool()
	serverRoots.AddCert(issuer.Certificate())
	serverRoots.AddCert(other.Certificate())
	transport.regular.TLSClientConfig.RootCAs = serverRoots
	transport.authenticated.TLSClientConfig.RootCAs = serverRoots
	check := func(target string, want int) {
		t.Helper()
		resp, err := client.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("got status %d, want %d", resp.StatusCode, want)
		}
	}
	check(issuer.URL+"/.well-known/openid-configuration", 204)
	check(other.URL+"/keys", 204)
	request, err := http.NewRequest("GET", other.URL+"/userinfo", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer test-only")
	if resp, err := client.Do(request); err == nil {
		resp.Body.Close()
		t.Fatal("sent a user token outside the issuer")
	}
	check(issuer.URL+"/redirect", 302)
	transport.regular.Proxy = func(*http.Request) (*url.URL, error) { return &url.URL{Scheme: "https", Host: "proxy.example"}, nil }
	if _, err := transport.authenticated.Proxy(httptest.NewRequest("GET", issuer.URL, nil)); err == nil {
		t.Fatal("credentialed HTTPS proxy allowed")
	}
}

func TestIssuerCredentialOptions(t *testing.T) {
	base, err := newIssuerHTTPClient("", true, "", "")
	if err != nil || !base.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify {
		t.Fatal("legacy settings changed")
	}
	cert, key, _ := issuerTestPair(t)
	for _, tc := range []struct {
		url, cert, key string
		insecure       bool
	}{
		{"https://id.example", cert, "", false}, {"https://id.example", "", key, false},
		{"http://id.example", cert, key, false}, {"https://id.example", cert, key, true},
		{"https://user@id.example", cert, key, false}, {"https://id.example", key, cert, false},
	} {
		if _, err := newIssuerHTTPClient(tc.url, tc.insecure, tc.cert, tc.key); err == nil {
			t.Error("accepted invalid provider client configuration")
		}
	}
}
