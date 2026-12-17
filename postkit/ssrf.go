// Package postkit provides pure-Go standard-library social publishing helpers:
// platform character counting, Bluesky UTF-8 facet extraction, deterministic
// thread splitting, pure-Go media header inspection and compliance checks,
// anti-ban preflight linting, and DNS-pinned SSRF-safe HTTP fetching.
package postkit

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrInvalidURL indicates a malformed or disallowed URL.
	ErrInvalidURL = errors.New("postkit: invalid url")
	// ErrBlockedAddress indicates a host or resolved IP falls in a blocked network range.
	ErrBlockedAddress = errors.New("postkit: blocked network address")
	// ErrTooManyRedirects indicates the redirect chain exceeded the configured maximum.
	ErrTooManyRedirects = errors.New("postkit: too many redirects")
	// ErrSchemeDowngrade indicates a redirect attempted to downgrade from https to http.
	ErrSchemeDowngrade = errors.New("postkit: redirect scheme downgrade blocked")
)

var ipv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

var blockedPrefixes = []netip.Prefix{
	// IPv4
	netip.MustParsePrefix("0.0.0.0/8"),       // "This network" / unspecified
	netip.MustParsePrefix("10.0.0.0/8"),      // RFC 1918 private
	netip.MustParsePrefix("100.64.0.0/10"),   // RFC 6598 CGNAT / shared address space
	netip.MustParsePrefix("127.0.0.0/8"),     // Loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // Link-local / cloud metadata
	netip.MustParsePrefix("172.16.0.0/12"),   // RFC 1918 private
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 relay anycast
	netip.MustParsePrefix("192.168.0.0/16"),  // RFC 1918 private
	netip.MustParsePrefix("198.18.0.0/15"),   // Benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("224.0.0.0/4"),     // Multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // Reserved / broadcast

	// IPv6 carve-outs inside 2000::/3 and belt-and-suspenders prefixes
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("::ffff:0:0/96"),
	netip.MustParsePrefix("::ffff:0:0:0/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("2001:10::/28"),
	netip.MustParsePrefix("2001:20::/28"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

// ValidateURL parses and validates raw as an HTTP or HTTPS URL suitable for
// SSRF-safe outbound requests. It rejects non-http(s) schemes, embedded
// credentials, empty or malformed hosts, invalid ports, and control characters.
func ValidateURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, fmt.Errorf("%w: empty url", ErrInvalidURL)
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < 0x20 || c == 0x7f {
			return nil, fmt.Errorf("%w: control character in url", ErrInvalidURL)
		}
	}
	if strings.TrimSpace(raw) != raw {
		return nil, fmt.Errorf("%w: leading or trailing whitespace", ErrInvalidURL)
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: scheme %q not allowed", ErrInvalidURL, u.Scheme)
	}
	u.Scheme = scheme

	if u.Opaque != "" {
		return nil, fmt.Errorf("%w: opaque url not allowed", ErrInvalidURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: credentials not allowed", ErrInvalidURL)
	}

	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: empty host", ErrInvalidURL)
	}
	if strings.TrimRight(host, ".") == "" {
		return nil, fmt.Errorf("%w: invalid host %q", ErrInvalidURL, host)
	}
	if strings.ContainsAny(host, " \t\r\n%\\/@") {
		return nil, fmt.Errorf("%w: disallowed character in host", ErrInvalidURL)
	}
	if strings.HasSuffix(u.Host, ":") {
		return nil, fmt.Errorf("%w: empty port in host %q", ErrInvalidURL, u.Host)
	}

	if portStr := u.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("%w: invalid port %q", ErrInvalidURL, portStr)
		}
	}
	return u, nil
}

// IsBlockedIP reports whether ip must be blocked by SSRF protections.
// IPv4-mapped IPv6 addresses (e.g. ::ffff:127.0.0.1) are unmapped first.
func IsBlockedIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return true
	}
	ip = ip.Unmap()
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() {
		return true
	}
	if ip.Is6() && !ipv6GlobalUnicast.Contains(ip) {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// IsBlockedHostname reports whether host is a reserved local or metadata name.
func IsBlockedHostname(host string) bool {
	h := strings.ToLower(strings.TrimRight(host, "."))
	return h == "" ||
		h == "localhost" ||
		strings.HasSuffix(h, ".localhost") ||
		h == "local" ||
		strings.HasSuffix(h, ".local") ||
		h == "metadata.google.internal" ||
		h == "internal" ||
		strings.HasSuffix(h, ".internal")
}

// SSRFOptions configures an SSRF-hardened http.Client.
type SSRFOptions struct {
	Timeout                     time.Duration
	MaxRedirects                int
	BlockSchemeDowngrade        bool
	AllowPrivateNetworksForTest bool
	LookupNetIP                 func(ctx context.Context, network, host string) ([]netip.Addr, error)
	TLSClientConfig             *tls.Config
}

// NewSafeHTTPClient constructs an *http.Client with environment proxies disabled,
// DNS-pinned DialContext rejecting any private/loopback/CGNAT/metadata/non-global IP,
// redirect hop re-validation, HTTPS->HTTP downgrade blocking, and cross-origin
// Authorization/Cookie header stripping.
func NewSafeHTTPClient(opts SSRFOptions) *http.Client {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	maxRedirects := opts.MaxRedirects
	if maxRedirects == 0 {
		maxRedirects = 5
	} else if maxRedirects < 0 {
		maxRedirects = 0
	}

	dialTimeout := timeout
	if dialTimeout > 10*time.Second {
		dialTimeout = 10 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}

	var tlsCfg *tls.Config
	if opts.TLSClientConfig != nil {
		tlsCfg = opts.TLSClientConfig.Clone()
		if tlsCfg.MinVersion == 0 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
	} else {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}

	lookup := opts.LookupNetIP
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}

	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           newSSRFDialContext(dialer, opts.AllowPrivateNetworksForTest, lookup),
		TLSClientConfig:       tlsCfg,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   dialTimeout,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}

	blockDowngrade := opts.BlockSchemeDowngrade
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fmt.Errorf("%w: exceeded limit of %d", ErrTooManyRedirects, maxRedirects)
			}
			validated, err := ValidateURL(req.URL.String())
			if err != nil {
				return err
			}
			if len(via) > 0 {
				prev := via[len(via)-1].URL
				if blockDowngrade && strings.EqualFold(prev.Scheme, "https") && strings.EqualFold(validated.Scheme, "http") {
					return fmt.Errorf("%w: %s -> %s", ErrSchemeDowngrade, prev.String(), validated.String())
				}
				if !sameOrigin(prev, validated) || !sameOrigin(via[0].URL, validated) {
					req.Header.Del("Authorization")
					req.Header.Del("Cookie")
				}
			}
			return nil
		},
	}
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	if strings.EqualFold(u.Scheme, "http") {
		return "80"
	}
	return ""
}

func newSSRFDialContext(
	dialer *net.Dialer,
	allowPrivate bool,
	lookup func(ctx context.Context, network, host string) ([]netip.Addr, error),
) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid dial address %q", ErrInvalidURL, addr)
		}
		if host == "" {
			return nil, fmt.Errorf("%w: empty dial host", ErrInvalidURL)
		}

		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			if !allowPrivate && IsBlockedIP(ip) {
				return nil, fmt.Errorf("%w: %s", ErrBlockedAddress, ip.String())
			}
			pinned := net.JoinHostPort(ip.Unmap().String(), port)
			return dialer.DialContext(ctx, network, pinned)
		}

		if !allowPrivate && IsBlockedHostname(host) {
			return nil, fmt.Errorf("%w: %s", ErrBlockedAddress, host)
		}

		ips, err := lookup(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: no addresses resolved for %s", ErrBlockedAddress, host)
		}

		verified := make([]netip.Addr, 0, len(ips))
		for _, ip := range ips {
			if !allowPrivate && IsBlockedIP(ip) {
				return nil, fmt.Errorf("%w: host %s resolved to blocked ip %s", ErrBlockedAddress, host, ip.String())
			}
			if !ip.IsValid() {
				return nil, fmt.Errorf("%w: invalid ip for host %s", ErrBlockedAddress, host)
			}
			verified = append(verified, ip.Unmap())
		}

		var lastErr error
		for _, ip := range verified {
			pinned := net.JoinHostPort(ip.String(), port)
			conn, dialErr := dialer.DialContext(ctx, network, pinned)
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}
