// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package peer reads what other OCM servers publish about themselves: the discovery document and the signing keys.
package peer

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/ocm/httpsig"
)

const maxResponseBytes = 1 << 20

// Host checks host [":" port] and returns it in lower case.
// A scheme, a path or user info is not part of a host and gets refused.
func Host(raw string) (string, error) {
	u, err := url.Parse("https://" + raw)
	if err != nil || u.Host != raw || u.Hostname() == "" || len(u.Hostname()) > 253 || strings.HasSuffix(raw, ":") {
		return "", errors.New("not in the form <host> or <host>:<port>")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", errors.New("invalid port")
		}
	}
	return strings.ToLower(raw), nil
}

// Discovery holds the parts of a discovery document that signing and the token exchange need.
type Discovery struct {
	host          string
	Enabled       bool     `json:"enabled"`
	Capabilities  []string `json:"capabilities"`
	JWKSURI       string   `json:"jwksUri"`
	TokenEndPoint string   `json:"tokenEndPoint"`
}

// Client fetches the metadata of peers. It connects to public addresses only,
// and to the private ones that the configuration names for a peer.
type Client struct {
	insecure    bool
	cooldown    time.Duration
	timeout     time.Duration
	private     map[string][]netip.AddrPort
	discoveries *cache[*Discovery]
	keys        *cache[[]byte]
}

// New returns a new Client. privatePeers maps the host of a peer to the private <ip>:<port> addresses it may use.
func New(timeout time.Duration, insecure bool, privatePeers map[string][]string) (*Client, error) {
	c := &Client{
		insecure: insecure, cooldown: refreshCooldown, timeout: timeout, private: map[string][]netip.AddrPort{},
		discoveries: newCache[*Discovery](), keys: newCache[[]byte](),
	}
	for peer, addresses := range privatePeers {
		host, err := Host(peer)
		if err != nil {
			return nil, fmt.Errorf("private peer %q: %w", peer, err)
		}
		for _, address := range addresses {
			socket, err := netip.ParseAddrPort(address)
			if err != nil {
				return nil, fmt.Errorf("private peer %q: %w", peer, err)
			}
			c.private[host] = append(c.private[host], netip.AddrPortFrom(socket.Addr().Unmap(), socket.Port()))
		}
	}
	return c, nil
}

// Discover returns the discovery document of the peer at host.
func (c *Client) Discover(ctx context.Context, host string) (*Discovery, error) {
	return c.discoveries.get(host, metadataTTL, func() (*Discovery, error) {
		data, err := c.fetch(ctx, host, "https://"+host+"/.well-known/ocm")
		if err != nil {
			// Nextcloud before 33 only has this address, and the nginx setup of the newer ones redirects the first
			legacy, legacyErr := c.fetch(ctx, host, "https://"+host+"/ocm-provider")
			if legacyErr != nil {
				return nil, err
			}
			data = legacy
		}
		d := &Discovery{host: host}
		if err := json.Unmarshal(data, d); err != nil {
			return nil, fmt.Errorf("invalid OCM discovery of %s: %w", host, err)
		}
		if !d.Enabled {
			return nil, fmt.Errorf("OCM is disabled on %s", host)
		}
		return d, nil
	})
}

// JWKS returns the published keys of a peer. refresh asks for a newer set than the cached one, which
// is honored once per cooldown: a peer must not make us fetch at will by naming keys it doesn't have.
func (c *Client) JWKS(ctx context.Context, d *Discovery, refresh bool) ([]byte, error) {
	maxAge := metadataTTL
	if refresh {
		maxAge = c.cooldown
	}
	return c.keys.get(d.host+" "+d.JWKSURI, maxAge, func() ([]byte, error) {
		if !strings.HasPrefix(d.JWKSURI, "https://") {
			return nil, fmt.Errorf("%s publishes no https jwksUri", d.host)
		}
		return c.fetch(ctx, d.host, d.JWKSURI)
	})
}

// Verify checks that the server at host signed r. body is the body of r, and endpoint the public URL of
// this server. Unless strict is set, a server that doesn't announce signing may send unsigned requests.
func (c *Client) Verify(ctx context.Context, r *http.Request, body []byte, endpoint, host string, strict bool) error {
	host, err := Host(host)
	if err != nil {
		return err
	}
	check := func(refresh bool) error {
		return httpsig.Verify(r, body, endpoint, func() ([]byte, error) {
			d, err := c.Discover(ctx, host)
			if err != nil {
				return nil, err
			}
			return c.JWKS(ctx, d, refresh)
		})
	}
	err = check(false)
	if errors.Is(err, httpsig.ErrUnknownKey) {
		// the server may have a new key since we got the set
		err = check(true)
	}
	if strict || !errors.Is(err, httpsig.ErrUnsigned) {
		return err
	}
	d, err := c.Discover(ctx, host)
	if err != nil {
		return err
	}
	if slices.Contains(d.Capabilities, "http-sig") {
		return httpsig.ErrUnsigned
	}
	return nil
}

func (c *Client) fetch(ctx context.Context, host, target string) ([]byte, error) {
	// other requests may wait for this answer, so it must not end with the one that asked first
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	return c.do(req, host)
}

// do sends req to the peer at host and returns the body of its answer.
func (c *Client) do(req *http.Request, host string) ([]byte, error) {
	// One transport per request, so that no peer gets a connection that was allowed for another one.
	client := &http.Client{
		Timeout: c.timeout,
		Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: c.insecure},
			DisableKeepAlives: true,
			DialContext: (&net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
				return c.checkAddress(host, address)
			}}).DialContext,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("%s answered with HTTP %d", req.URL, resp.StatusCode)
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized {
			// no token, for example because the share is gone
			return nil, errtypes.PermissionDenied(err.Error())
		}
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponseBytes {
		return nil, fmt.Errorf("the answer of %s is too large", req.URL)
	}
	return data, nil
}

func (c *Client) checkAddress(host, address string) error {
	socket, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := socket.Addr().Unmap()
	if IsPublicIP(ip.AsSlice()) || slices.Contains(c.private[host], netip.AddrPortFrom(ip, socket.Port())) {
		return nil
	}
	return fmt.Errorf("refusing to connect to the non-public address %s of %s", address, host)
}

// 64:ff9b::/96 embeds an IPv4 address in its low 32 bits (RFC 6052), so on a
// NAT64 network it can still reach internal hosts.
var nat64WellKnownPrefix = net.IPNet{IP: net.ParseIP("64:ff9b::"), Mask: net.CIDRMask(96, 128)}

// IsPublicIP rejects the addresses of local and private networks.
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
