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
		{"Host without a port matches the default port", []string{"api.stripe.com"}, "https://api.stripe.com/v1", true},
		{"Host without a port matches any other port", []string{"api.stripe.com"}, "http://api.stripe.com:8080/v1", true},
		{"Subdomain entry does not match its parent", []string{"api.stripe.com"}, "https://stripe.com/", false},
		{"Host with a port matches that port", []string{"api:8080"}, "http://api:8080/x", true},
		{"Host with a port refuses another port", []string{"api:8080"}, "http://api:9090/x", false},
		{"Port 80 matches an http URL without a port", []string{"api:80"}, "http://api/x", true},
		{"Port 443 matches an https URL without a port", []string{"api:443"}, "https://api/x", true},
		{"Port 80 does not match an https URL without a port", []string{"api:80"}, "https://api/x", false},
		{"Wildcard matches a direct subdomain", []string{"*.example.com"}, "https://a.example.com/", true},
		{"Wildcard matches a deeper subdomain", []string{"*.example.com"}, "https://a.b.example.com/", true},
		{"Wildcard does not match the bare domain", []string{"*.example.com"}, "https://example.com/", false},
		{"Wildcard with a port matches that port", []string{"*.example.com:8443"}, "https://a.example.com:8443/", true},
		{"Wildcard with a port refuses another port", []string{"*.example.com:8443"}, "https://a.example.com/", false},
		{"Exact host does not match with another domain appended", []string{"example.com"}, "https://example.com.evil.net/", false},
		{"Wildcard does not match with another domain appended", []string{"*.example.com"}, "https://example.com.evil.net/", false},
		{"Wildcard does not match a name that only ends the same", []string{"*.example.com"}, "https://badexample.com/", false},
		{"IPv4 entry matches that address", []string{"10.0.0.5"}, "http://10.0.0.5/", true},
		{"IPv4 entry with a port matches that port", []string{"10.0.0.5:8080"}, "http://10.0.0.5:8080/", true},
		{"IPv4 entry with a port refuses another port", []string{"10.0.0.5:8080"}, "http://10.0.0.5:9090/", false},
		{"IPv4 entry refuses another address", []string{"10.0.0.5"}, "http://10.0.0.6/", false},
		{"IP entry does not match a name", []string{"127.0.0.1"}, "http://localhost/", false},
		{"Name entry does not match an IP", []string{"*.0.1"}, "http://127.0.0.1/", false},
		{"IPv6 entry with a port matches that port", []string{"[::1]:8080"}, "http://[::1]:8080/", true},
		{"IPv6 entry with a port refuses another port", []string{"[::1]:8080"}, "http://[::1]:9090/", false},
		{"Bare IPv6 entry matches any port", []string{"::1"}, "http://[::1]:9000/", true},
		{"Bracketed IPv6 entry without a port matches", []string{"[::1]"}, "http://[::1]/", true},
		{"Entry case is ignored", []string{"API.Example.COM"}, "https://api.example.com/", true},
		{"URL case is ignored", []string{"api.example.com"}, "https://API.EXAMPLE.com/", true},
		{"Trailing dot in the entry is ignored", []string{"api.example.com."}, "https://api.example.com/", true},
		{"Trailing dot in the URL is ignored", []string{"api.example.com"}, "https://api.example.com./", true},
		{"Any entry in the list can match", []string{"a.com", "b.com"}, "https://b.com/", true},
		{"Spaces around an entry are trimmed", []string{"  b.com "}, "https://b.com/", true},
		{"Unknown scheme has no default port", []string{"api:80"}, "ftp://api/", false},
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
