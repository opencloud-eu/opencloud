package proxy

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	stdlog "log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/opencloud-eu/opencloud/pkg/log"
	revactx "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/middleware"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/proxy/policy"
	"github.com/opencloud-eu/opencloud/services/proxy/pkg/router"
	"github.com/rs/zerolog"

	pkgmiddleware "github.com/opencloud-eu/opencloud/pkg/middleware"
)

// securityHeaders are the headers that the Security middleware sets on every
// response, with one value each. The proxy removes them from the responses of
// the backends, so that its own value is the only one.
//
// Not in the list: Content-Security-Policy, since a browser enforces every
// policy it gets, so a backend's own policy only adds restrictions; and
// Strict-Transport-Security, which the Security middleware doesn't send on
// every response.
var securityHeaders = []string{
	"Referrer-Policy",
	"X-Content-Type-Options",
	"X-Frame-Options",
	"X-Permitted-Cross-Domain-Policies",
	"X-Robots-Tag",
	"X-XSS-Protection",
}

// MultiHostReverseProxy extends "httputil" to support multiple hosts with different policies
type MultiHostReverseProxy struct {
	httputil.ReverseProxy
	// Directors holds policy        route type        method    endpoint         Director
	Directors      map[string]map[config.RouteType]map[string]map[string]func(req *http.Request)
	PolicySelector policy.Selector
	logger         log.Logger
	config         *config.Config
	// fullDuplexWarning logs that full duplex is unavailable only once: it
	// fails for every request when it fails at all
	fullDuplexWarning sync.Once
}

// NewMultiHostReverseProxy creates a new MultiHostReverseProxy
func NewMultiHostReverseProxy(opts ...Option) (*MultiHostReverseProxy, error) {
	options := newOptions(opts...)

	rp := &MultiHostReverseProxy{
		ReverseProxy: httputil.ReverseProxy{
			ErrorLog: stdlog.New(options.Logger, "", 0),
		},
		Directors: make(map[string]map[config.RouteType]map[string]map[string]func(req *http.Request)),
		logger:    options.Logger,
		config:    options.Config,
	}

	rp.Rewrite = func(r *httputil.ProxyRequest) {
		var remoteUserHeader string
		// Check if datagateway middleware already handled this request
		if skip, _ := r.In.Context().Value(middleware.DatagatewaySkipRoutingKey).(bool); skip {
			r.SetXForwarded()
		} else {
			// Fallback to standard service routing logic
			ri := router.ContextRoutingInfo(r.In.Context())
			ri.Rewrite()(r)
			remoteUserHeader = ri.RemoteUserHeader()
		}

		// SetXForwarded uses the peer, which is the reverse proxy in front of us.
		// Tell the services who the client is, reva reads it e.g. for OCM.
		client := pkgmiddleware.ClientAddress(r.In)
		r.Out.Header.Set("X-Forwarded-For", client)
		// a service behind us reading the same header, e.g. collaboration with
		// OC_CLIENT_IP_HEADER, must not get a value we ignored
		if h := options.Config.ClientIP.Header; h != "" {
			r.Out.Header.Set(h, client)
		}

		if remoteUserHeader != "" {
			// On opted-in routes this header must come only from the resolved user.
			// CGI/WSGI backends can map hyphens and underscores to the same variable.
			name := strings.ReplaceAll(remoteUserHeader, "_", "-")
			for k := range r.Out.Header {
				if strings.EqualFold(strings.ReplaceAll(k, "_", "-"), name) {
					delete(r.Out.Header, k)
				}
			}
			user, _ := revactx.ContextGetUser(r.In.Context())
			if id := user.GetId().GetOpaqueId(); id != "" {
				r.Out.Header.Set(remoteUserHeader, id)
			}
		}
	}

	// The Security middleware sets these headers for every response. A
	// backend that sets them too, e.g. the built-in IDP, would add a second,
	// conflicting value.
	rp.ModifyResponse = func(res *http.Response) error {
		for _, h := range securityHeaders {
			res.Header.Del(h)
		}
		return nil
	}

	rp.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, err error) {
		reqLogger := zerolog.Ctx(req.Context())
		if ev := reqLogger.Error(); ev.Enabled() {
			ev.Err(err).Msg("error happened in MultiHostReverseProxy")
		} else {
			rp.logger.Err(err).Msg("error happened in MultiHostReverseProxy")
		}
		rw.WriteHeader(http.StatusBadGateway)
	}

	tlsConf := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: options.Config.InsecureBackends, //nolint:gosec
	}
	if options.Config.BackendHTTPSCACert != "" {
		certs := x509.NewCertPool()
		pemData, err := os.ReadFile(options.Config.BackendHTTPSCACert)
		if err != nil {
			return nil, err
		}
		if !certs.AppendCertsFromPEM(pemData) {
			return nil, errors.New("Error initializing Proxy. Adding CA cert failed")
		}
		tlsConf.RootCAs = certs
	}
	// equals http.DefaultTransport except TLSClientConfig
	rp.Transport = &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   options.Config.HTTP.Client.DialTimeout,
			KeepAlive: options.Config.HTTP.Client.DialKeepAlive,
		}).DialContext,
		ForceAttemptHTTP2:     options.Config.HTTP.Client.ForceAttemptHTTP2,
		MaxIdleConns:          options.Config.HTTP.Client.MaxIdleConns,
		MaxIdleConnsPerHost:   options.Config.HTTP.Client.MaxIdleConnsPerHost,
		IdleConnTimeout:       options.Config.HTTP.Client.IdleConnTimeout,
		TLSHandshakeTimeout:   options.Config.HTTP.Client.TLSHandshakeTimeout,
		ExpectContinueTimeout: options.Config.HTTP.Client.ExpectContinueTimeout,
		TLSClientConfig:       tlsConf,
	}
	return rp, nil
}

func (p *MultiHostReverseProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The transport forwards the request body while the response is already
	// on its way back: for a body with a Content-Length, it reads the body
	// once more after the last byte, to see the EOF. Without full duplex, the
	// HTTP/1.1 server consumes and closes what is left of the request body
	// when the response headers go out, and if that happens before the
	// transport's last read, the read fails and the transport closes the
	// backend connection, cutting off the response it is still copying.
	// See https://github.com/opencloud-eu/opencloud/issues/4211
	// HTTP/2 is always full duplex.
	if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
		// only happens when a middleware wraps the ResponseWriter without Unwrap
		p.fullDuplexWarning.Do(func() {
			p.logger.Warn().Err(err).Msg("could not enable full duplex for proxied requests")
		})
	}
	p.ReverseProxy.ServeHTTP(&keepHeadersWriter{ResponseWriter: w, before: w.Header().Clone()}, r)
}

// keepHeadersWriter puts the headers that were set before the reverse proxy,
// e.g. by the Security middleware, back on the final response after an
// informational (1xx) response of the backend, such as 100 Continue:
// httputil.ReverseProxy forwards it and then clears all headers of the
// ResponseWriter. See https://github.com/opencloud-eu/opencloud/issues/4284
type keepHeadersWriter struct {
	http.ResponseWriter

	before        http.Header
	informational bool
}

func (w *keepHeadersWriter) WriteHeader(code int) {
	if isInformational(code) {
		w.informational = true
	} else {
		w.restore()
	}
	w.ResponseWriter.WriteHeader(code)
}

// Hijack puts the headers back before the connection is taken over: for 101
// Switching Protocols, httputil.ReverseProxy writes the headers itself on the
// hijacked connection, without calling WriteHeader.
func (w *keepHeadersWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.restore()
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

// Unwrap lets http.ResponseController reach the ResponseWriter, e.g. to flush
// or to hijack the connection for 101 Switching Protocols.
func (w *keepHeadersWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// restore puts the headers set before the reverse proxy back after an
// informational response, in the same order as without it: first the headers
// set before the reverse proxy, then the backend's.
func (w *keepHeadersWriter) restore() {
	if !w.informational {
		return
	}
	h := w.Header()
	for name, values := range w.before {
		h[name] = append(slices.Clone(values), h[name]...)
	}
	w.informational = false
}

// isInformational tells whether code is the status of an informational
// response, one that is followed by the final response. 101 Switching
// Protocols is the final response of its request.
func isInformational(code int) bool {
	return code >= 100 && code < 200 && code != http.StatusSwitchingProtocols
}
