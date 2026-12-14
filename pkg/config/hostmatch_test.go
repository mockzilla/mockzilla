package config

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostMatcher(t *testing.T) {
	tests := []struct {
		name     string
		patterns []string
		url      string
		want     bool
	}{
		{"exact, any port", []string{"api.stripe.com"}, "https://api.stripe.com/v1", true},
		{"exact, other port", []string{"api.stripe.com"}, "http://api.stripe.com:8080/v1", true},
		{"exact, other host", []string{"api.stripe.com"}, "https://stripe.com/", false},
		{"port matches", []string{"api:8080"}, "http://api:8080/x", true},
		{"port differs", []string{"api:8080"}, "http://api:9090/x", false},
		{"port pattern, scheme default http", []string{"api:80"}, "http://api/x", true},
		{"port pattern, scheme default https", []string{"api:443"}, "https://api/x", true},
		{"port pattern, https URL is not 80", []string{"api:80"}, "https://api/x", false},
		{"wildcard one level", []string{"*.example.com"}, "https://a.example.com/", true},
		{"wildcard deep", []string{"*.example.com"}, "https://a.b.example.com/", true},
		{"wildcard not apex", []string{"*.example.com"}, "https://example.com/", false},
		{"wildcard with port", []string{"*.example.com:8443"}, "https://a.example.com:8443/", true},
		{"wildcard with other port", []string{"*.example.com:8443"}, "https://a.example.com/", false},
		{"suffix trick, exact", []string{"example.com"}, "https://example.com.evil.net/", false},
		{"suffix trick, wildcard", []string{"*.example.com"}, "https://example.com.evil.net/", false},
		{"prefix trick, wildcard", []string{"*.example.com"}, "https://badexample.com/", false},
		{"ipv4 literal", []string{"10.0.0.5"}, "http://10.0.0.5/", true},
		{"ipv4 literal with port", []string{"10.0.0.5:8080"}, "http://10.0.0.5:8080/", true},
		{"ipv4 literal wrong port", []string{"10.0.0.5:8080"}, "http://10.0.0.5:9090/", false},
		{"ipv4 literal other ip", []string{"10.0.0.5"}, "http://10.0.0.6/", false},
		{"ip pattern does not match a name", []string{"127.0.0.1"}, "http://localhost/", false},
		{"name pattern does not match an ip", []string{"*.0.1"}, "http://127.0.0.1/", false},
		{"ipv6 bracket with port", []string{"[::1]:8080"}, "http://[::1]:8080/", true},
		{"ipv6 bracket wrong port", []string{"[::1]:8080"}, "http://[::1]:9090/", false},
		{"ipv6 bare", []string{"::1"}, "http://[::1]:9000/", true},
		{"ipv6 bracket without port", []string{"[::1]"}, "http://[::1]/", true},
		{"case", []string{"API.Example.COM"}, "https://api.example.com/", true},
		{"case in URL", []string{"api.example.com"}, "https://API.EXAMPLE.com/", true},
		{"trailing dot in pattern", []string{"api.example.com."}, "https://api.example.com/", true},
		{"trailing dot in URL", []string{"api.example.com"}, "https://api.example.com./", true},
		{"second entry matches", []string{"a.com", "b.com"}, "https://b.com/", true},
		{"spaces around entry", []string{"  b.com "}, "https://b.com/", true},
		{"unknown scheme has no default port", []string{"api:80"}, "ftp://api/", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := ParseAllowHosts(tt.patterns)
			require.NoError(t, err)
			u, err := url.Parse(tt.url)
			require.NoError(t, err)
			assert.Equal(t, tt.want, m.MatchURL(u))
		})
	}
}

func TestHostMatcherAddr(t *testing.T) {
	m, err := ParseAllowHosts([]string{"api:8080", "[::1]:9000"})
	require.NoError(t, err)
	assert.True(t, m.MatchAddr("api:8080"))
	assert.True(t, m.MatchAddr("[::1]:9000"))
	assert.False(t, m.MatchAddr("api:80"))
	assert.False(t, m.MatchAddr("api"))

	var none *HostMatcher
	assert.False(t, none.MatchAddr("api:8080"))
	assert.Empty(t, none.Key())
	assert.Equal(t, "api:8080,[::1]:9000", m.Key())
}

func TestParseAllowHostsEmpty(t *testing.T) {
	m, err := ParseAllowHosts(nil)
	assert.NoError(t, err)
	assert.Nil(t, m)
}

func TestParseAllowHostsInvalid(t *testing.T) {
	tests := []struct {
		entry  string
		reason error
	}{
		{"", errEmptyEntry},
		{"  ", errEmptyEntry},
		{"*", errWildcardPlacement},
		{"*.", errWildcardPlacement},
		{"a.*.com", errWildcardPlacement},
		{"foo*.com", errWildcardPlacement},
		{"*foo.com", errWildcardPlacement},
		{"**.com", errWildcardPlacement},
		{"*.*.com", errWildcardPlacement},
		{"https://api.example.com", errNotBareHost},
		{"api.example.com/v1", errNotBareHost},
		{"api.example.com?x=1", errNotBareHost},
		{"user@host", errNotBareHost},
		{"bad host", errNotBareHost},
		{"api:", errEmptyPort},
		{"[::1]:", errEmptyPort},
		{"api:0", errBadPort},
		{"api:65536", errBadPort},
		{"api:abc", errBadPort},
		{"api:-1", errBadPort},
		{"[::1]:99999", errBadPort},
		{"[::1", errMissingBracket},
		{"[::1]x", errTextAfterBracket},
		{"[10.0.0.1]:80", errNotIPv6InBrackets},
		{"a:b:c", errIPv6NeedsBrackets},
		{":8080", errEmptyHost},
		{"a..b", errEmptyLabel},
		{".example.com", errEmptyLabel},
		{"ex_ample!.com", errBadHostNameCharacter},
		{"*.10.0.0.1", errWildcardIP},
		{"fe80::1%eth0", errIPv6Zone},
	}
	for _, tt := range tests {
		t.Run(tt.entry, func(t *testing.T) {
			m, err := ParseAllowHosts([]string{"ok.example.com", tt.entry})
			assert.Nil(t, m)
			assert.ErrorIs(t, err, ErrInvalidAllowHosts)
			assert.ErrorIs(t, err, tt.reason)
		})
	}
}

func TestParseAllowHostsMessageNamesTheEntry(t *testing.T) {
	_, err := ParseAllowHosts([]string{"https://x.com"})
	assert.EqualError(t, err, `invalid upstream.allowHosts entry "https://x.com": use a bare host or host:port, not a URL or path`)
}
