// Package ssrftest contains tests for pkg/request SSRF validation. It lives
// in a separate directory so it can compile even when the parent package's
// pre-existing _test.go files do not.
package ssrftest

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/cloudreve/Cloudreve/v4/pkg/request"
	"github.com/stretchr/testify/assert"
)

func TestValidateExternalURL_Scheme(t *testing.T) {
	ctx := context.Background()
	cases := []string{
		"file:///etc/passwd",
		"gopher://example.com/_GET",
		"dict://127.0.0.1:11211/stat",
		"ldap://x",
		"javascript:alert(1)",
		"",
	}
	for _, raw := range cases {
		err := request.ValidateExternalURL(ctx, raw, request.SSRFOptions{})
		assert.ErrorIs(t, err, request.ErrUnsafeURL, "raw=%q", raw)
	}
}

func TestValidateExternalURL_LocalLiterals(t *testing.T) {
	ctx := context.Background()
	cases := []string{
		"http://localhost/x",
		"http://LOCALHOST:8080/x",
		"http://ip6-localhost/x",
		"http://service.localhost/x",
		"https://localhost.localdomain/x",
	}
	for _, raw := range cases {
		err := request.ValidateExternalURL(ctx, raw, request.SSRFOptions{})
		assert.ErrorIs(t, err, request.ErrUnsafeURL, "raw=%q", raw)
	}
}

func TestValidateExternalURL_IPLiterals(t *testing.T) {
	ctx := context.Background()
	cases := []string{
		"http://127.0.0.1:7777/secret",
		"http://[::1]:7780/v6secret",
		"http://10.0.0.5/internal",
		"http://172.16.5.5/internal",
		"http://192.168.1.1/router",
		"http://169.254.169.254/latest/meta",
		"http://169.254.42.42/link-local",
		"http://[fe80::1]/link-local-v6",
		"http://[fc00::1]/ula",
		"http://0.0.0.0/x",
		"http://[::]/x",
		"http://100.64.0.1/cgnat",
		"http://[::ffff:127.0.0.1]/v4mapped",
		"http://[::ffff:10.0.0.1]/v4mappedpriv",
		"http://224.0.0.1/multicast",
	}
	for _, raw := range cases {
		err := request.ValidateExternalURL(ctx, raw, request.SSRFOptions{})
		assert.ErrorIs(t, err, request.ErrUnsafeURL, "raw=%q", raw)
	}
}

func TestValidateExternalURL_PublicIP(t *testing.T) {
	ctx := context.Background()
	cases := []string{
		"http://1.1.1.1/",
		"https://8.8.8.8/",
		"http://[2606:4700:4700::1111]/",
	}
	for _, raw := range cases {
		err := request.ValidateExternalURL(ctx, raw, request.SSRFOptions{})
		assert.NoError(t, err, "raw=%q", raw)
	}
}

func TestValidateExternalURL_AllowedHostBypass(t *testing.T) {
	ctx := context.Background()

	opt := request.SSRFOptions{AllowedHosts: []string{"localhost"}}
	for _, raw := range []string{
		"http://localhost/file.zip",
		"http://LOCALHOST:8080/file.zip",
	} {
		assert.NoError(t, request.ValidateExternalURL(ctx, raw, opt), "raw=%q", raw)
	}

	opt = request.SSRFOptions{AllowedHosts: []string{"cloudreve.example.com"}}
	assert.NoError(t, request.ValidateExternalURL(ctx, "https://cloudreve.example.com/x", opt))

	opt = request.SSRFOptions{AllowedHosts: []string{"127.0.0.1"}}
	assert.NoError(t, request.ValidateExternalURL(ctx, "http://127.0.0.1:7777/secret", opt))
}

func TestValidateExternalURL_Disabled(t *testing.T) {
	ctx := context.Background()
	opt := request.SSRFOptions{Disabled: true}

	// Everything passes when the operator has explicitly disabled validation.
	for _, raw := range []string{
		"http://127.0.0.1:7777/secret",
		"http://localhost/x",
		"file:///etc/passwd",
		"http://169.254.169.254/latest",
	} {
		assert.NoError(t, request.ValidateExternalURL(ctx, raw, opt), "raw=%q", raw)
	}
}

func TestValidateExternalURL_AllowedCIDR(t *testing.T) {
	ctx := context.Background()

	// LAN range allowlist lets a NAS at 192.168.10.50 through.
	opt := request.SSRFOptions{AllowedCIDRs: []string{"192.168.10.0/24"}}
	assert.NoError(t, request.ValidateExternalURL(ctx,
		"http://192.168.10.50/share/file.zip", opt))

	// IPs outside the allowlisted CIDR remain rejected.
	err := request.ValidateExternalURL(ctx,
		"http://192.168.11.50/share/file.zip", opt)
	assert.ErrorIs(t, err, request.ErrUnsafeURL)

	// IPv6 ULA allowlist.
	opt = request.SSRFOptions{AllowedCIDRs: []string{"fd00::/8"}}
	assert.NoError(t, request.ValidateExternalURL(ctx,
		"http://[fd12:3456::1]/x", opt))

	// Malformed CIDRs are silently dropped without affecting other entries.
	opt = request.SSRFOptions{AllowedCIDRs: []string{"not-a-cidr", "10.0.0.0/8"}}
	assert.NoError(t, request.ValidateExternalURL(ctx, "http://10.5.5.5/x", opt))
}

func TestValidateExternalURL_Magnet(t *testing.T) {
	ctx := context.Background()

	// DHT-only magnet (no tracker/web seed) is allowed.
	assert.NoError(t, request.ValidateExternalURL(ctx,
		"magnet:?xt=urn:btih:c12fe1c06bba254a9dc9f519b335aa7c1367a88a",
		request.SSRFOptions{}))

	// Internal tracker URL is rejected.
	err := request.ValidateExternalURL(ctx,
		"magnet:?xt=urn:btih:abc&tr=http://127.0.0.1:7777/announce",
		request.SSRFOptions{})
	assert.ErrorIs(t, err, request.ErrUnsafeURL)

	// Internal web seed is rejected.
	err = request.ValidateExternalURL(ctx,
		"magnet:?xt=urn:btih:abc&ws=http://10.0.0.1/seed",
		request.SSRFOptions{})
	assert.ErrorIs(t, err, request.ErrUnsafeURL)

	// Public tracker is allowed.
	assert.NoError(t, request.ValidateExternalURL(ctx,
		"magnet:?xt=urn:btih:abc&tr=udp://tracker.opentrackr.org:1337/announce",
		request.SSRFOptions{}))
}

func TestSanitizeExternalURL_MagnetStripsUnsafe(t *testing.T) {
	ctx := context.Background()

	// DHT-only magnet (no tracker/web seed) is unchanged.
	dhtOnly := "magnet:?xt=urn:btih:c12fe1c06bba254a9dc9f519b335aa7c1367a88a"
	sanitized, stripped, err := request.SanitizeExternalURL(ctx, dhtOnly, request.SSRFOptions{})
	assert.NoError(t, err)
	assert.Equal(t, dhtOnly, sanitized)
	assert.Empty(t, stripped)

	// Mixed magnet: unsafe tr/ws/xs/as entries are stripped while preserving xt, dn, dht, and safe trackers.
	mixed := "magnet:?xt=urn:btih:c12fe1c06bba254a9dc9f519b335aa7c1367a88a" +
		"&dn=My+File" +
		"&tr=http://127.0.0.1:7777/announce" +
		"&tr=http://[::1]:8080/a" +
		"&tr=http://localhost/a" +
		"&tr=udp://1.1.1.1:1337/announce" +
		"&ws=http://10.0.0.1/seed" +
		"&as=http://0.0.0.0/a" +
		"&TR=http://192.168.1.1/a" +
		"&xs=file:///etc/passwd" +
		"&tr=dht://1234.dht/announce"
	sanitized, stripped, err = request.SanitizeExternalURL(ctx, mixed, request.SSRFOptions{})
	assert.NoError(t, err)
	assert.Equal(t,
		"magnet:?xt=urn:btih:c12fe1c06bba254a9dc9f519b335aa7c1367a88a&dn=My+File&tr=udp://1.1.1.1:1337/announce&tr=dht://1234.dht/announce",
		sanitized,
	)
	assert.Len(t, stripped, 7)

	// Magnet where all trackers are unsafe falls back to DHT-only magnet without error.
	allUnsafe := "magnet:?xt=urn:btih:abc&tr=http://127.0.0.1:7777/announce"
	sanitized, stripped, err = request.SanitizeExternalURL(ctx, allUnsafe, request.SSRFOptions{})
	assert.NoError(t, err)
	assert.Equal(t, "magnet:?xt=urn:btih:abc", sanitized)
	assert.Equal(t, []string{"tr=http://127.0.0.1:7777/announce"}, stripped)

	// Unresolvable tracker hostname is stripped without failing the magnet download.
	failingResolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			return nil, errors.New("dns lookup failed")
		},
	}
	withDeadTracker := "magnet:?xt=urn:btih:abc&tr=udp://dead.invalid:1337/announce&tr=udp://1.1.1.1:1337/announce"
	sanitized, stripped, err = request.SanitizeExternalURL(ctx, withDeadTracker, request.SSRFOptions{Resolver: failingResolver})
	assert.NoError(t, err)
	assert.Equal(t, "magnet:?xt=urn:btih:abc&tr=udp://1.1.1.1:1337/announce", sanitized)
	assert.Equal(t, []string{"tr=udp://dead.invalid:1337/announce"}, stripped)

	// AllowedHosts and Disabled preserve loopback trackers.
	loopbackMagnet := "magnet:?xt=urn:btih:abc&tr=http://127.0.0.1:7777/announce"
	sanitized, stripped, err = request.SanitizeExternalURL(ctx, loopbackMagnet, request.SSRFOptions{AllowedHosts: []string{"127.0.0.1"}})
	assert.NoError(t, err)
	assert.Equal(t, loopbackMagnet, sanitized)
	assert.Empty(t, stripped)

	sanitized, stripped, err = request.SanitizeExternalURL(ctx, loopbackMagnet, request.SSRFOptions{Disabled: true})
	assert.NoError(t, err)
	assert.Equal(t, loopbackMagnet, sanitized)
	assert.Empty(t, stripped)
}

func TestSanitizeExternalURL_NonMagnet(t *testing.T) {
	ctx := context.Background()

	sanitized, stripped, err := request.SanitizeExternalURL(ctx, "http://1.1.1.1/file.zip", request.SSRFOptions{})
	assert.NoError(t, err)
	assert.Equal(t, "http://1.1.1.1/file.zip", sanitized)
	assert.Empty(t, stripped)

	for _, raw := range []string{
		"http://127.0.0.1:7777/secret",
		"file:///etc/passwd",
	} {
		_, _, err := request.SanitizeExternalURL(ctx, raw, request.SSRFOptions{})
		assert.ErrorIs(t, err, request.ErrUnsafeURL, "raw=%q", raw)
	}
}
