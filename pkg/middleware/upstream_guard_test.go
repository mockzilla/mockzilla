package middleware

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"

	"github.com/mockzilla/mockzilla/v2/pkg/config"
	assert2 "github.com/stretchr/testify/assert"
)

func TestIsBlockedUpstreamAddr(t *testing.T) {
	tests := []struct {
		name             string
		ip               string
		wantAllowPrivate bool
		wantStrict       bool
	}{
		{"link-local v4", "169.254.169.254", true, true},
		{"link-local v4 other", "169.254.0.1", true, true},
		{"link-local v6", "fe80::1", true, true},
		{"v6 metadata", "fd00:ec2::254", true, true},
		{"v6 pod identity", "fd00:ec2::23", true, true},
		{"shared metadata", "100.100.100.200", true, true},
		{"mapped link-local", "::ffff:169.254.169.254", true, true},
		{"mapped link-local hex", "::ffff:a9fe:a9fe", true, true},
		{"compatible link-local", "::169.254.169.254", true, true},
		{"nat64 link-local", "64:ff9b::a9fe:a9fe", true, true},
		{"6to4 link-local", "2002:a9fe:a9fe::1", true, true},
		{"loopback v4", "127.0.0.1", false, true},
		{"loopback v6", "::1", false, true},
		{"mapped loopback", "::ffff:127.0.0.1", false, true},
		{"private 10", "10.1.2.3", false, true},
		{"private 172", "172.16.0.1", false, true},
		{"private 192", "192.168.1.1", false, true},
		{"unique local", "fd12::1", false, true},
		{"shared space", "100.64.0.1", false, true},
		{"unspecified v4", "0.0.0.0", false, true},
		{"this network", "0.1.2.3", false, true},
		{"unspecified v6", "::", false, true},
		{"multicast v4", "224.0.0.1", false, true},
		{"multicast v6", "ff02::1", false, true},
		{"broadcast", "255.255.255.255", false, true},
		{"mapped private", "::ffff:10.0.0.1", false, true},
		{"public v4", "8.8.8.8", false, false},
		{"public v6", "2606:4700:4700::1111", false, false},
		{"mapped public", "::ffff:8.8.8.8", false, false},
		{"just outside 172.16/12", "172.32.0.1", false, false},
		{"just outside 100.64/10", "100.128.0.1", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := netip.MustParseAddr(tt.ip)
			assert2.Equal(t, tt.wantAllowPrivate, isBlockedUpstreamAddr(ip, true), "allowPrivate on")
			assert2.Equal(t, tt.wantStrict, isBlockedUpstreamAddr(ip, false), "allowPrivate off")
		})
	}
}

func TestUpstreamAddressGuard(t *testing.T) {
	assert := assert2.New(t)

	fallback := func(captured *string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*captured = GetUpstreamError(r)
			_, _ = w.Write([]byte("generated"))
		})
	}

	newUpstream := func(hits *int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*hits++
			_, _ = w.Write([]byte("from upstream"))
		}))
	}

	run := func(params *Params, req *http.Request, upstreamErr *string) *BufferedWriter {
		w := NewBufferedResponseWriter()
		chain := CreateConfigOverrideMiddleware(params)(CreateUpstreamRequestMiddleware(params)(fallback(upstreamErr)))
		chain.ServeHTTP(w, req)
		waitForAsync()
		return w
	}

	svcWithUpstream := func(url string) *config.ServiceConfig {
		return &config.ServiceConfig{
			Name:           "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{URL: url}},
		}
	}

	t.Run("metadata address is refused by default", func(t *testing.T) {
		var upErr string
		params := newTestParams(svcWithUpstream("http://169.254.169.254"))
		w := run(params, httptest.NewRequest(http.MethodGet, "/test/latest/meta-data", nil), &upErr)

		assert.Equal("generated", string(w.buf))
		assert.Contains(upErr, "upstream address not allowed: 169.254.169.254 (cloud metadata address)")
	})

	t.Run("metadata address is refused when set by header", func(t *testing.T) {
		var upErr string
		params := newTestParams(svcWithUpstream("http://example.invalid"))
		req := httptest.NewRequest(http.MethodGet, "/test/latest", nil)
		req.Header.Set("X-Mockzilla-Upstream-Url", "http://[::ffff:169.254.169.254]")
		w := run(params, req, &upErr)

		assert.Equal("generated", string(w.buf))
		assert.Contains(upErr, "upstream address not allowed: 169.254.169.254")
	})

	t.Run("loopback via service config", func(t *testing.T) {
		hits := 0
		srv := newUpstream(&hits)
		defer srv.Close()

		var upErr string
		params := newTestParams(svcWithUpstream(srv.URL))
		w := run(params, httptest.NewRequest(http.MethodGet, "/test/foo", nil), &upErr)
		assert.Equal("generated", string(w.buf))
		assert.Contains(upErr, "upstream address not allowed: 127.0.0.1 (private address; set upstream.allowPrivate: true to allow it)")
		assert.Equal(0, hits)

		params = newTestParams(svcWithUpstream(srv.URL))
		params.SetUpstreamAllowPrivate(true)
		upErr = ""
		w = run(params, httptest.NewRequest(http.MethodGet, "/test/foo", nil), &upErr)
		assert.Equal("from upstream", string(w.buf))
		assert.Empty(upErr)
		assert.Equal(1, hits)
	})

	t.Run("loopback via header", func(t *testing.T) {
		hits := 0
		srv := newUpstream(&hits)
		defer srv.Close()

		newReq := func() *http.Request {
			req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
			req.Header.Set("X-Mockzilla-Upstream-Url", srv.URL)
			return req
		}

		var upErr string
		params := newTestParams(svcWithUpstream("http://example.invalid"))
		w := run(params, newReq(), &upErr)
		assert.Equal("generated", string(w.buf))
		assert.Contains(upErr, "upstream address not allowed: 127.0.0.1")
		assert.Equal(0, hits)

		params = newTestParams(svcWithUpstream("http://example.invalid"))
		params.SetUpstreamAllowPrivate(true)
		upErr = ""
		w = run(params, newReq(), &upErr)
		assert.Equal("from upstream", string(w.buf))
		assert.Equal(1, hits)
	})

	t.Run("redirect to a blocked address is refused", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
		}))
		defer srv.Close()

		var upErr string
		params := newTestParams(svcWithUpstream(srv.URL))
		params.SetUpstreamAllowPrivate(true)
		w := run(params, httptest.NewRequest(http.MethodGet, "/test/foo", nil), &upErr)

		assert.Equal("generated", string(w.buf))
		assert.Contains(upErr, "upstream address not allowed: 169.254.169.254 (cloud metadata address)")
	})
}

func TestGuardProxy(t *testing.T) {
	proxyURL, _ := url.Parse("http://proxy.example:3128")
	via := func(*http.Request) (*url.URL, error) { return proxyURL, nil }
	none := func(*http.Request) (*url.URL, error) { return nil, nil }

	tests := []struct {
		name         string
		base         func(*http.Request) (*url.URL, error)
		allowPrivate bool
		target       string
		refused      bool
	}{
		{"metadata IP, off", via, false, "http://169.254.169.254/latest/api/token", true},
		{"metadata IP, on", via, true, "http://169.254.169.254/latest/api/token", true},
		{"mapped metadata IP, off", via, false, "http://[::ffff:169.254.169.254]/", true},
		{"mapped metadata IP, on", via, true, "http://[::ffff:169.254.169.254]/", true},
		{"v6 metadata, on", via, true, "http://[fd00:ec2::254]/", true},
		{"loopback IP, off", via, false, "http://127.0.0.1/", true},
		{"loopback IP, on", via, true, "http://127.0.0.1/", false},
		{"private IP, off", via, false, "http://10.1.2.3/", true},
		{"private IP, on", via, true, "http://10.1.2.3/", false},
		{"name resolving to loopback, off", via, false, "http://localhost/", true},
		{"name resolving to loopback, on", via, true, "http://localhost/", false},
		{"public IP, off", via, false, "http://8.8.8.8/", false},
		{"public IP, on", via, true, "http://8.8.8.8/", false},
		{"unresolvable name, off", via, false, "http://does-not-resolve.invalid/", false},
		{"no proxy leaves the dial check in charge", none, false, "http://169.254.169.254/", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &upstreamGuard{allowPrivate: tt.allowPrivate}
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			got, err := g.guardProxy(tt.base)(req)
			if tt.refused {
				assert2.ErrorIs(t, err, errUpstreamAddressNotAllowed)
				assert2.Nil(t, got)
				return
			}
			assert2.NoError(t, err)
			p, _ := tt.base(req)
			_, recorded := g.proxies.Load("proxy.example:3128")
			assert2.Equal(t, p != nil, recorded)
		})
	}
}

func TestProxyDialAddr(t *testing.T) {
	tests := map[string]string{
		"http://p":          "p:80",
		"https://p":         "p:443",
		"socks5://p":        "p:1080",
		"socks5h://p":       "p:1080",
		"http://p:3128":     "p:3128",
		"http://[::1]:3128": "[::1]:3128",
		"http://[::1]":      "[::1]:80",
	}
	for in, want := range tests {
		u, _ := url.Parse(in)
		assert2.Equal(t, want, proxyDialAddr(u), in)
	}
}

func TestUpstreamTransportProxy(t *testing.T) {
	var seen []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Host)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)

	tr := newUpstreamTransport(false, func(*http.Request) (*url.URL, error) { return proxyURL, nil })
	client := &http.Client{Transport: tr}

	resp, err := client.Get("http://203.0.113.10/")
	assert2.NoError(t, err)
	if resp != nil {
		_ = resp.Body.Close()
		assert2.Equal(t, http.StatusOK, resp.StatusCode)
	}
	assert2.Equal(t, []string{"203.0.113.10"}, seen)

	_, err = client.Get("http://127.0.0.1:9/")
	assert2.ErrorIs(t, err, errUpstreamAddressNotAllowed)
	assert2.Len(t, seen, 1)
}
