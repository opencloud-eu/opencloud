// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package peer restricts notification metadata and delivery to authorized HTTPS destinations.
package peer

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	ocmprovider "github.com/cs3org/go-cs3apis/cs3/ocm/provider/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	"github.com/opencloud-eu/reva/v3/pkg/ocm/providerdomain"
	"google.golang.org/grpc"
)

const maxMetadataBytes = 1 << 20

var errNotificationDestination = errors.New("invalid OCM notification destination")

// Directory supplies the configured authority for alternate peer endpoints.
type Directory interface {
	ListAllProviders(context.Context, *ocmprovider.ListAllProvidersRequest, ...grpc.CallOption) (*ocmprovider.ListAllProvidersResponse, error)
}

// Client applies the OCM destination policy to metadata and delivery.
type Client struct {
	insecure     bool
	timeout      time.Duration
	privatePeers map[string][]netip.AddrPort
}

// New validates each explicit private peer socket before accepting requests.
func New(insecure bool, timeout time.Duration, privatePeers map[string][]string) (*Client, error) {
	c := &Client{insecure: insecure, timeout: timeout, privatePeers: make(map[string][]netip.AddrPort)}
	for provider, addresses := range privatePeers {
		domain, err := providerdomain.CanonicalOCMHost(provider)
		if err != nil {
			return nil, errors.New("invalid provider in http_sig_private_peers")
		}
		for _, address := range addresses {
			socket, err := netip.ParseAddrPort(address)
			if err != nil || socket.Port() == 0 || socket.Addr().Zone() != "" ||
				socket.Addr().IsUnspecified() || socket.Addr().IsMulticast() {
				return nil, errors.New("http_sig_private_peers requires explicit IP addresses and ports")
			}
			c.privatePeers[domain] = append(c.privatePeers[domain], netip.AddrPortFrom(socket.Addr().Unmap(), socket.Port()))
		}
	}
	return c, nil
}

// ParseURL accepts an HTTPS URL with a valid authority and no userinfo or fragment.
func ParseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.Contains(raw, "#") ||
		strings.HasSuffix(u.Host, ":") {
		return nil, errNotificationDestination
	}
	if _, err := providerdomain.CanonicalOCMHost(u.Host); err != nil {
		return nil, errNotificationDestination
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, errNotificationDestination
		}
	}
	return u, nil
}

// discoveryMetadata projects only the notification fields. Other resource
// protocols can use wire formats that differ across OCM providers.
type discoveryMetadata struct {
	domain       string
	Enabled      bool     `json:"enabled"`
	Endpoint     string   `json:"endPoint"`
	Capabilities []string `json:"capabilities"`
	Criteria     []string `json:"criteria"`
	JWKSURI      string   `json:"jwksUri"`
}

// Discover fetches enabled HTTPS metadata directly from the peer's domain.
func (c *Client) Discover(ctx context.Context, domain string) (discoveryMetadata, error) {
	var discovery discoveryMetadata
	target, err := ParseURL("https://" + domain + "/.well-known/ocm")
	if err != nil {
		return discovery, err
	}
	data, err := c.get(ctx, target, c.privatePeers[domain])
	if err != nil {
		return discovery, err
	}
	if err := json.Unmarshal(data, &discovery); err != nil || !discovery.Enabled {
		return discovery, errors.New("invalid OCM discovery response")
	}
	discovery.domain = domain
	return discovery, nil
}

func authorized(ctx context.Context, domain, authority string, directory Directory) bool {
	if domain == authority {
		return true
	}
	// ListAllProviders is already available to unauthenticated OCM requests.
	info, err := directory.ListAllProviders(ctx, &ocmprovider.ListAllProvidersRequest{})
	if err != nil || info.GetStatus().GetCode() != rpc.Code_CODE_OK {
		return false
	}
	for _, provider := range info.GetProviders() {
		if !strings.EqualFold(provider.GetDomain(), domain) {
			continue
		}
		for _, service := range provider.GetServices() {
			if host, err := providerdomain.CanonicalOCMHost(service.GetHost()); err == nil && host == authority {
				return true
			}
		}
	}
	return false
}

// Endpoint validates the announced authority before a notification can be sent.
func (c *Client) Endpoint(ctx context.Context, domain, endpoint string, directory Directory) (*url.URL, error) {
	target, err := ParseURL(endpoint)
	if err != nil {
		return nil, err
	}
	authority, _ := providerdomain.CanonicalOCMHost(target.Host)
	if !authorized(ctx, domain, authority, directory) {
		return nil, errNotificationDestination
	}
	return target, nil
}

// JWKS retrieves the current keys. Metadata can delegate JWKS to a public
// origin only. Private destinations require an explicitly configured authority.
func (c *Client) JWKS(ctx context.Context, domain string, directory Directory) ([]byte, error) {
	discovery, err := c.Discover(ctx, domain)
	if err != nil {
		return nil, err
	}
	return c.FetchJWKS(ctx, discovery, directory)
}

// FetchJWKS retrieves keys using the sender and metadata captured by Discover.
func (c *Client) FetchJWKS(ctx context.Context, discovery discoveryMetadata, directory Directory) ([]byte, error) {
	target, private, err := c.jwksTarget(ctx, discovery.domain, discovery, directory)
	if err != nil {
		return nil, err
	}
	return c.get(ctx, target, private)
}

func (c *Client) jwksTarget(ctx context.Context, domain string, discovery discoveryMetadata, directory Directory) (*url.URL, []netip.AddrPort, error) {
	target, err := ParseURL(discovery.JWKSURI)
	if err != nil {
		return nil, nil, err
	}
	authority, _ := providerdomain.CanonicalOCMHost(target.Host)
	if authorized(ctx, domain, authority, directory) {
		return target, c.privatePeers[domain], nil
	}
	if endpoint, err := ParseURL(discovery.Endpoint); err == nil && strings.EqualFold(endpoint.Host, target.Host) {
		return target, nil, nil
	}
	return nil, nil, errNotificationDestination
}

// HTTPClient creates a direct client for a previously validated peer URL.
// The caller closes idle connections when the operation completes.
func (c *Client) HTTPClient(domain string) *http.Client {
	return c.httpClient(c.privatePeers[domain])
}

func (c *Client) httpClient(private []netip.AddrPort) *http.Client {
	transport := &http.Transport{
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: c.insecure},
		ForceAttemptHTTP2: true,
		DialContext: (&net.Dialer{
			Timeout: c.timeout,
			Control: func(_, address string, _ syscall.RawConn) error {
				return checkNotificationAddress(address, private)
			},
		}).DialContext,
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       c.timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *Client) get(ctx context.Context, endpoint *url.URL, private []netip.AddrPort) ([]byte, error) {
	client := c.httpClient(private)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, errNotificationDestination
	}
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return nil, errors.New("OCM notification metadata request failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil || len(data) > maxMetadataBytes {
		return nil, errors.New("invalid OCM notification metadata size")
	}
	return data, nil
}

func checkNotificationAddress(address string, private []netip.AddrPort) error {
	socket, err := netip.ParseAddrPort(address)
	if err != nil || socket.Addr().Zone() != "" {
		return errNotificationDestination
	}
	ip := socket.Addr().Unmap()
	if slices.Contains(private, netip.AddrPortFrom(ip, socket.Port())) ||
		(ip.IsGlobalUnicast() && IsPublicIP(ip.AsSlice())) {
		return nil
	}
	return errNotificationDestination
}

// IsPublicIP rejects addresses used for local and private networking.
// 64:ff9b::/96 embeds an IPv4 address in its low 32 bits (RFC 6052), so on a
// NAT64 network it can still reach internal hosts.
var nat64WellKnownPrefix = net.IPNet{IP: net.ParseIP("64:ff9b::"), Mask: net.CIDRMask(96, 128)}

func IsPublicIP(ip net.IP) bool {
	if nat64WellKnownPrefix.Contains(ip) {
		v6 := ip.To16()
		return IsPublicIP(net.IPv4(v6[12], v6[13], v6[14], v6[15]))
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	// 100.64.0.0/10 is carrier-grade NAT, which net.IP.IsPrivate does not cover
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1]&0xc0 == 64 {
		return false
	}
	return true
}
