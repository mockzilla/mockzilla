package middleware

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mockzilla/mockzilla/v2/pkg/config"
	"github.com/mockzilla/mockzilla/v2/pkg/db"
	assert2 "github.com/stretchr/testify/assert"
)

func TestApplyUpstreamOverride(t *testing.T) {
	headers := map[string]string{"x-api-key": "configured"}
	for name, tc := range map[string]struct {
		configured, header string
		keeps              bool
	}{
		"same host":                 {"https://api.example.com", "https://api.example.com/v2", true},
		"same host in capitals":     {"https://api.example.com", "https://API.example.com", true},
		"http to https":             {"http://api.example.com", "https://api.example.com", true},
		"https to http":             {"https://api.example.com", "http://api.example.com", false},
		"another host":              {"https://api.example.com", "https://example.org", false},
		"another port":              {"https://api.example.com", "https://api.example.com:8443", false},
		"a subdomain":               {"https://example.com", "https://api.example.com", false},
		"the host as a user name":   {"https://api.example.com", "https://api.example.com@example.org", false},
		"the host as a path":        {"https://api.example.com", "https://example.org/api.example.com", false},
		"no scheme":                 {"https://api.example.com", "api.example.com", false},
		"a letter that folds to s":  {"https://api.stripe.example", "https://api.\u017ftripe.example", false},
		"a letter that folds to k":  {"https://api.k.example", "https://api.\u212a.example", false},
		"no host in either":         {"api.example.com", "http://", false},
		"a URL that does not parse": {"https://api.example.com", "https://api.example.com\\@example.org", false},
	} {
		t.Run(name, func(t *testing.T) {
			assert := assert2.New(t)
			cfg := &config.UpstreamConfig{URL: tc.configured, Headers: headers}
			req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
			req = req.WithContext(context.WithValue(req.Context(), upstreamOverrideKey, &upstreamOverride{url: tc.header}))

			got := applyUpstreamOverride(req, cfg)

			assert.Equal(tc.header, got.URL)
			if tc.keeps {
				assert.Equal(headers, got.Headers)
			} else {
				assert.Empty(got.Headers)
			}
			assert.Equal(headers, cfg.Headers)
		})
	}
}

func TestCreateUpstreamRequestMiddleware(t *testing.T) {
	assert := assert2.New(t)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("Hello, from local!"))
	})

	t.Run("upstream service response is used if present", func(t *testing.T) {
		var receivedHeaders http.Header
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedHeaders = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"message": "Hello, from remote!"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		req.Header.Set("Authorization", "Bearer 123")
		req.Header.Set("X-Test", "test")

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"message": "Hello, from remote!"}`, string(w.buf))

		// Check that headers were forwarded to upstream
		assert.Equal("Bearer 123", receivedHeaders.Get("Authorization"))
		assert.Equal("test", receivedHeaders.Get("X-Test"))
		assert.Equal("Mockzilla/2.0", receivedHeaders.Get("User-Agent"))

		// Check history
		assert.Len(params.DB().History().Recent(context.Background(), 10), 1)
		rec := latestHistory(params)
		assert.NotNil(rec)
		assert.Equal(200, rec.Response.StatusCode)
		assert.Equal([]byte(`{"message": "Hello, from remote!"}`), rec.Response.Body)
	})

	t.Run("upstream non-200 success status code is preserved", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id": "new-resource"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodPost, "/test/resource", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"id": "new-resource"}`, string(w.buf))
		assert.Equal(http.StatusCreated, w.statusCode)

		// Check history preserves status code
		rec := latestHistory(params)
		assert.NotNil(rec)
		assert.Equal(http.StatusCreated, rec.Response.StatusCode)
	})

	t.Run("X-Mockzilla headers are stripped before forwarding to upstream", func(t *testing.T) {
		var receivedHeaders http.Header
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedHeaders = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		req.Header.Set("Authorization", "Bearer 123")
		req.Header.Set("X-Mockzilla-Latency", "200ms")
		req.Header.Set("X-Mockzilla-Context", "eyJmb28iOiJiYXIifQ==")

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("Bearer 123", receivedHeaders.Get("Authorization"))
		assert.Empty(receivedHeaders.Get("X-Mockzilla-Latency"))
		assert.Empty(receivedHeaders.Get("X-Mockzilla-Context"))
	})

	t.Run("X-Mockzilla-Upstream-Headers allowlist keeps only listed headers for upstream", func(t *testing.T) {
		var receivedHeaders http.Header
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedHeaders = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		req.Header.Set("Authorization", "Basic internal-creds")
		req.Header.Set("Smartum-Version", "2020-04-02")
		req.Header.Set("X-Custom", "keep-me")
		req.Header.Set("Cookie", "session=abc")
		req.Header.Set("X-Mockzilla-Upstream-Headers", "Smartum-Version,X-Custom")

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("2020-04-02", receivedHeaders.Get("Smartum-Version"))
		assert.Equal("keep-me", receivedHeaders.Get("X-Custom"))
		assert.Empty(receivedHeaders.Get("Authorization"))
		assert.Empty(receivedHeaders.Get("Cookie"))
		assert.Empty(receivedHeaders.Get("X-Mockzilla-Upstream-Headers"))
	})

	t.Run("X-Mockzilla headers are never forwarded even when listed in the allowlist", func(t *testing.T) {
		var receivedHeaders http.Header
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedHeaders = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		req.Header.Set("X-Custom", "keep-me")
		req.Header.Set("X-Mockzilla-Latency", "200ms")
		req.Header.Set("X-Mockzilla-Context", "eyJmb28iOiJiYXIifQ==")
		req.Header.Set("X-Mockzilla-Upstream-Headers", "X-Custom,X-Mockzilla-Latency,x-mockzilla-context,X-Mockzilla-Upstream-Headers")

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("keep-me", receivedHeaders.Get("X-Custom"))
		for name := range receivedHeaders {
			assert.False(strings.HasPrefix(name, "X-Mockzilla-"), "forwarded %s", name)
		}
	})

	t.Run("query parameters are forwarded to upstream", func(t *testing.T) {
		var receivedURL string
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedURL = r.URL.String()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"message": "OK"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/payment/charge?reference=abc-123&amount=1000", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"message": "OK"}`, string(w.buf))
		assert.Equal("/payment/charge?reference=abc-123&amount=1000", receivedURL)
	})

	t.Run("upstream content-type header is forwarded", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"ok":true}`, string(w.buf))
		assert.Equal("application/json; charset=utf-8", w.header.Get("Content-Type"))

		// Check history has content-type
		rec := latestHistory(params)
		assert.NotNil(rec)
		assert.Equal("application/json; charset=utf-8", rec.Response.ContentType)
	})

	t.Run("gzip upstream response is decompressed", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Type", "application/json")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write([]byte(`{"compressed": true}`))
			_ = gz.Close()
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/gzip", nil)
		req.Header.Set("Accept-Encoding", "gzip")

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"compressed": true}`, string(w.buf))
	})

	t.Run("configured upstream headers are applied", func(t *testing.T) {
		var receivedHeaders http.Header
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedHeaders = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/headers", nil)
		req.Header.Set("Authorization", "Bearer original")

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
				Headers: map[string]string{
					"Authorization": "Bearer configured",
					"X-Custom":      "custom-value",
				},
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"ok":true}`, string(w.buf))
		assert.Equal("Bearer configured", receivedHeaders.Get("Authorization"))
		assert.Equal("custom-value", receivedHeaders.Get("X-Custom"))
	})

	t.Run("sets X-Mockzilla-Source header to upstream", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"from":"upstream"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/source", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(ResponseHeaderSourceUpstream, w.header.Get(ResponseHeaderSource))
	})

	t.Run("history is present", func(t *testing.T) {
		rcvdBody := ""
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rcvdBodyBts, _ := io.ReadAll(r.Body)
			rcvdBody = string(rcvdBodyBts)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"message": "Hello, from remote!"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		body := io.NopCloser(strings.NewReader(`{"foo": "bar"}`))
		req := httptest.NewRequest(http.MethodPost, "/foo/resource", body)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "foo",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		resp := &db.HistoryResponse{
			Body:           []byte("cached"),
			StatusCode:     http.StatusOK,
			ContentType:    "application/json",
			IsFromUpstream: true,
		}
		params.DB().History().Set(context.Background(), "/foo/resource", &db.HistoryRequest{
			Method: http.MethodPost,
			URL:    "/foo/resource",
			Body:   []byte(`{"bar": "car"}`),
		}, resp)

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"message": "Hello, from remote!"}`, string(w.buf))
		assert.Equal(`{"foo": "bar"}`, rcvdBody)

		// Check history - 2 entries: the seeded one + the new upstream result
		assert.Len(params.DB().History().Recent(context.Background(), 10), 2)
		rec := latestHistory(params)
		assert.NotNil(rec)
		assert.Equal(200, rec.Response.StatusCode)
		assert.Equal([]byte(`{"message": "Hello, from remote!"}`), rec.Response.Body)
	})

	t.Run("upstream response populates the request cache", func(t *testing.T) {
		upstreamCalls := 0
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"from":"upstream"}`))
		}))
		defer upstreamServer.Close()

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name:  "test",
			Cache: &config.CacheConfig{Requests: true},
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/resource", nil)
		CreateUpstreamRequestMiddleware(params)(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"from":"upstream"}`, string(w.buf))
		assert.Equal(1, upstreamCalls)

		// Cache-read runs ahead of upstream, so the next request never leaves the process.
		w2 := NewBufferedResponseWriter()
		req2 := httptest.NewRequest(http.MethodGet, "/test/resource", nil)
		CreateCacheReadMiddleware(params)(handler).ServeHTTP(w2, req2)

		assert.Equal(`{"from":"upstream"}`, string(w2.buf))
		assert.Equal(ResponseHeaderSourceCache, w2.header.Get(ResponseHeaderSource))
		assert.Equal(1, upstreamCalls)
	})

	t.Run("not called if url is empty", func(t *testing.T) {
		callCount := 0
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callCount++
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"message": "OK"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name:           "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("Hello, from local!", string(w.buf))
		assert.Equal(0, callCount)
	})

	t.Run("upstream service response fails", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message": "Internal Server Error!"}`))
		}))

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("Hello, from local!", string(w.buf))
	})

	t.Run("request create fails", func(t *testing.T) {
		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: "ht tps://example.com",
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("Hello, from local!", string(w.buf))
	})

	t.Run("upstream service times out", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(200 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"message": "OK"}`))
		}))

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL:     upstreamServer.URL,
				Timeout: 50 * time.Millisecond,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("Hello, from local!", string(w.buf))
	})

	t.Run("400 returns upstream error by default (fail-on 400-499 except 401,403)", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message": "Bad Request"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"message": "Bad Request"}`, string(w.buf))
		assert.Equal(http.StatusBadRequest, w.statusCode)
		assert.Equal("application/json", w.header.Get("Content-Type"))
		assert.Equal(ResponseHeaderSourceUpstream, w.header.Get(ResponseHeaderSource))
	})

	t.Run("401 falls back to generator by default (excepted from 4xx range)", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message": "Unauthorized"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("Hello, from local!", string(w.buf))
	})

	t.Run("404 returns upstream error by default (4xx in range, not excepted)", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message": "Not Found"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"message": "Not Found"}`, string(w.buf))
		assert.Equal(http.StatusNotFound, w.statusCode)
		assert.Equal(ResponseHeaderSourceUpstream, w.header.Get(ResponseHeaderSource))
	})

	t.Run("403 falls back to generator by default (excepted from 4xx range)", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message": "Forbidden"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("Hello, from local!", string(w.buf))
	})

	t.Run("4xx falls back to generator when fail-on is empty", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message": "Unauthorized"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL:    upstreamServer.URL,
				FailOn: &config.HTTPStatusMatchConfig{},
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("Hello, from local!", string(w.buf))
	})

	t.Run("5xx falls back to generator by default", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"message": "Bad Gateway"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal("Hello, from local!", string(w.buf))
	})

	t.Run("sticky source skips upstream for all clients after generator fallback", func(t *testing.T) {
		upstreamCalls := 0
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls++
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error": "server down"}`))
		}))
		defer upstreamServer.Close()

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL:           upstreamServer.URL,
				StickyTimeout: 30 * time.Second,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)

		// First request: upstream fails, falls back to generator, sets sticky marker
		w1 := NewBufferedResponseWriter()
		req1 := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		req1.RemoteAddr = "10.0.0.1:12345"
		f(handler).ServeHTTP(w1, req1)
		waitForAsync()

		assert.Equal(1, upstreamCalls)
		assert.Equal("Hello, from local!", string(w1.buf))

		// Second request from a different client: upstream is skipped (service-wide sticky)
		w2 := NewBufferedResponseWriter()
		req2 := httptest.NewRequest(http.MethodGet, "/test/bar", nil)
		req2.RemoteAddr = "10.0.0.99:9999"
		f(handler).ServeHTTP(w2, req2)
		waitForAsync()

		assert.Equal(1, upstreamCalls) // still 1 - upstream was not called
		assert.Equal("Hello, from local!", string(w2.buf))
	})

	t.Run("sticky source cleared on successful upstream response", func(t *testing.T) {
		callCount := 0
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callCount++
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok": true}`))
		}))
		defer upstreamServer.Close()

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL:           upstreamServer.URL,
				StickyTimeout: 30 * time.Second,
			}},
		})

		// Pre-set a sticky marker for this service
		params.DB().Table("sticky_source").Set(context.Background(), "test", "generated", 30*time.Second)

		f := CreateUpstreamRequestMiddleware(params)

		// Verify sticky marker exists
		_, exists := params.DB().Table("sticky_source").Get(context.Background(), "test")
		assert.True(exists)

		// Request hits sticky, goes to generator
		w1 := NewBufferedResponseWriter()
		req1 := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		f(handler).ServeHTTP(w1, req1)
		waitForAsync()

		assert.Equal(0, callCount) // upstream was skipped
		assert.Equal("Hello, from local!", string(w1.buf))

		// Now clear sticky and verify upstream is called again
		params.DB().Table("sticky_source").Delete(context.Background(), "test")

		w2 := NewBufferedResponseWriter()
		req2 := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		f(handler).ServeHTTP(w2, req2)
		waitForAsync()

		assert.Equal(1, callCount) // upstream was called
		assert.Equal(`{"ok": true}`, string(w2.buf))

		// Successful response should have cleared the marker
		_, exists = params.DB().Table("sticky_source").Get(context.Background(), "test")
		assert.False(exists)
	})

	t.Run("sticky source not set when fail-on matches", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error": "bad request"}`))
		}))
		defer upstreamServer.Close()

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL:           upstreamServer.URL,
				StickyTimeout: 30 * time.Second,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		// fail-on matched (400 is in default range), so error returned directly
		assert.Equal(http.StatusBadRequest, w.statusCode)

		// No sticky marker should be set for the service
		_, exists := params.DB().Table("sticky_source").Get(context.Background(), "test")
		assert.False(exists)
	})

	t.Run("sticky source not used when sticky-timeout is zero", func(t *testing.T) {
		upstreamCalls := 0
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls++
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error": "fail"}`))
		}))
		defer upstreamServer.Close()

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)

		w1 := NewBufferedResponseWriter()
		req1 := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		f(handler).ServeHTTP(w1, req1)
		waitForAsync()

		// Second request - upstream should still be called (no sticky behavior)
		w2 := NewBufferedResponseWriter()
		req2 := httptest.NewRequest(http.MethodGet, "/test/bar", nil)
		f(handler).ServeHTTP(w2, req2)
		waitForAsync()

		assert.Equal(2, upstreamCalls)
	})

	t.Run("custom fail-on includes 5xx", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"message": "Bad Gateway"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)

		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
				FailOn: &config.HTTPStatusMatchConfig{
					{Range: "400-599"},
				},
			}},
		})

		f := CreateUpstreamRequestMiddleware(params)
		f(handler).ServeHTTP(w, req)
		waitForAsync()

		assert.Equal(`{"message": "Bad Gateway"}`, string(w.buf))
		assert.Equal(http.StatusBadGateway, w.statusCode)
	})

}

func TestUpstreamURLHeader(t *testing.T) {
	assert := assert2.New(t)

	newServer := func(body string, hits *int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*hits++
			_, _ = w.Write([]byte(body))
		}))
	}
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("generated"))
	})
	run := func(svc *config.ServiceConfig, header *string) string {
		params := newLocalUpstreamParams(svc)
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		req.Header.Set("X-Caller", "caller")
		if header != nil {
			req.Header.Set("X-Mockzilla-Upstream-Url", *header)
		}
		w := NewBufferedResponseWriter()
		CreateConfigOverrideMiddleware(params)(CreateUpstreamRequestMiddleware(params)(fallback)).ServeHTTP(w, req)
		waitForAsync()
		return string(w.buf)
	}
	str := func(s string) *string { return &s }

	t.Run("ignored when no upstream is configured", func(t *testing.T) {
		hits := 0
		srv := newServer("header upstream", &hits)
		defer srv.Close()

		assert.Equal("generated", run(&config.ServiceConfig{Name: "test"}, str(srv.URL)))
		assert.Equal(0, hits)
	})

	t.Run("replaces a service-level upstream", func(t *testing.T) {
		svcHits, hdrHits := 0, 0
		svcSrv := newServer("service upstream", &svcHits)
		defer svcSrv.Close()
		hdrSrv := newServer("header upstream", &hdrHits)
		defer hdrSrv.Close()

		svc := &config.ServiceConfig{
			Name:           "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{URL: svcSrv.URL}},
		}
		assert.Equal("header upstream", run(svc, str(hdrSrv.URL)))
		assert.Equal(0, svcHits)
		assert.Equal(1, hdrHits)
		assert.Equal(svcSrv.URL, svc.Upstream.URL)
	})

	t.Run("replaces an endpoint-level upstream", func(t *testing.T) {
		svcHits, epHits, hdrHits := 0, 0, 0
		svcSrv := newServer("service upstream", &svcHits)
		defer svcSrv.Close()
		epSrv := newServer("endpoint upstream", &epHits)
		defer epSrv.Close()
		hdrSrv := newServer("header upstream", &hdrHits)
		defer hdrSrv.Close()

		svc := &config.ServiceConfig{
			Name:           "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{URL: svcSrv.URL}},
			Endpoints: map[string]map[string]*config.EndpointConfig{
				"/foo": {http.MethodGet: {BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{URL: epSrv.URL}}}},
			},
		}
		assert.Equal("endpoint upstream", run(svc, nil))
		assert.Equal("header upstream", run(svc, str(hdrSrv.URL)))
		assert.Equal(1, epHits)
		assert.Equal(1, hdrHits)
		assert.Equal(0, svcHits)
		assert.Equal(epSrv.URL, svc.Endpoints["/foo"][http.MethodGet].Upstream.URL)
	})

	t.Run("empty header disables a service-level and an endpoint-level upstream", func(t *testing.T) {
		hits := 0
		srv := newServer("upstream", &hits)
		defer srv.Close()

		svc := &config.ServiceConfig{
			Name:           "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{URL: srv.URL}},
		}
		assert.Equal("generated", run(svc, str("")))

		svc = &config.ServiceConfig{
			Name: "test",
			Endpoints: map[string]map[string]*config.EndpointConfig{
				"/foo": {http.MethodGet: {BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{URL: srv.URL}}}},
			},
		}
		assert.Equal("generated", run(svc, str("")))
		assert.Equal(0, hits)
		assert.Equal(srv.URL, svc.Endpoints["/foo"][http.MethodGet].Upstream.URL)
	})

	t.Run("configured headers go to the configured host only", func(t *testing.T) {
		var received *http.Request
		record := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received = r
			_, _ = w.Write([]byte("upstream"))
		})
		configured, other := httptest.NewServer(record), httptest.NewServer(record)
		defer configured.Close()
		defer other.Close()

		upstream := &config.UpstreamConfig{URL: configured.URL + "/v1", Headers: map[string]string{"x-api-key": "configured"}}
		for _, svc := range []*config.ServiceConfig{
			{Name: "test", BehaviorConfig: config.BehaviorConfig{Upstream: upstream}},
			{Name: "test", Endpoints: map[string]map[string]*config.EndpointConfig{
				"/foo": {http.MethodGet: {BehaviorConfig: config.BehaviorConfig{Upstream: upstream}}},
			}},
		} {
			assert.Equal("upstream", run(svc, str(other.URL)))
			assert.Equal("/foo", received.URL.Path)
			assert.Empty(received.Header.Values("X-Api-Key"))
			assert.Equal("caller", received.Header.Get("X-Caller"))

			assert.Equal("upstream", run(svc, str(configured.URL+"/v2")))
			assert.Equal("/v2/foo", received.URL.Path)
			assert.Equal("configured", received.Header.Get("X-Api-Key"))

			assert.Equal("upstream", run(svc, nil))
			assert.Equal("/v1/foo", received.URL.Path)
			assert.Equal("configured", received.Header.Get("X-Api-Key"))
		}
	})
}

func TestGetUpstreamError(t *testing.T) {
	assert := assert2.New(t)

	t.Run("returns empty string when no upstream error is set", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/", nil)
		assert.Equal("", GetUpstreamError(req))
	})

	t.Run("returns the stored upstream error string", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/", nil)
		ctx := context.WithValue(req.Context(), upstreamErrorKey, "dial tcp: refused")
		req = req.WithContext(ctx)
		assert.Equal("dial tcp: refused", GetUpstreamError(req))
	})

	t.Run("returns empty when key holds a non-string value", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/", nil)
		ctx := context.WithValue(req.Context(), upstreamErrorKey, 42)
		req = req.WithContext(ctx)
		assert.Equal("", GetUpstreamError(req))
	})
}

func TestDropHeadersOffHost(t *testing.T) {
	assert := assert2.New(t)

	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("generated"))
	})
	run := func(upstreamURL string) string {
		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL:     upstreamURL,
				Headers: map[string]string{"Authorization": "Bearer configured", "x-api-key": "configured"},
			}},
		})
		req := httptest.NewRequest(http.MethodGet, "/test/start", nil)
		req.Header.Set("X-Caller", "caller")
		w := NewBufferedResponseWriter()
		CreateUpstreamRequestMiddleware(params)(fallback).ServeHTTP(w, req)
		waitForAsync()
		return string(w.buf)
	}

	t.Run("a redirect to another host does not get the configured headers", func(t *testing.T) {
		var received http.Header
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received = r.Header.Clone()
			_, _ = w.Write([]byte("other host"))
		}))
		defer other.Close()
		upstream := httptest.NewServer(http.RedirectHandler(other.URL+"/end", http.StatusTemporaryRedirect))
		defer upstream.Close()

		assert.Equal("other host", run(upstream.URL))
		assert.Empty(received.Values("Authorization"))
		assert.Empty(received.Values("X-Api-Key"))
		assert.Equal("caller", received.Get("X-Caller"))
	})

	t.Run("a redirect on the same host keeps them", func(t *testing.T) {
		var received http.Header
		mux := http.NewServeMux()
		mux.Handle("/start", http.RedirectHandler("/end", http.StatusTemporaryRedirect))
		mux.HandleFunc("/end", func(w http.ResponseWriter, r *http.Request) {
			received = r.Header.Clone()
			_, _ = w.Write([]byte("same host"))
		})
		upstream := httptest.NewServer(mux)
		defer upstream.Close()

		assert.Equal("same host", run(upstream.URL))
		assert.Equal("Bearer configured", received.Get("Authorization"))
		assert.Equal("configured", received.Get("X-Api-Key"))
	})

	t.Run("a redirect on the same host keeps them only while it stays as safe", func(t *testing.T) {
		for _, tc := range []struct{ from, to, want string }{
			{"https", "http", ""},
			{"http", "https", "configured"},
			{"https", "https", "configured"},
		} {
			first := httptest.NewRequest(http.MethodGet, tc.from+"://api.example.com/start", nil)
			next := httptest.NewRequest(http.MethodGet, tc.to+"://api.example.com/end", nil)
			next.Header.Set("X-Api-Key", "configured")

			err := dropHeadersOffHost(map[string]string{"x-api-key": "configured"})(next, []*http.Request{first})

			assert.NoError(err)
			assert.Equal(tc.want, next.Header.Get("X-Api-Key"), "%s to %s", tc.from, tc.to)
		}
	})

	t.Run("a redirect loop stops and falls back to the generator", func(t *testing.T) {
		hits := 0
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			http.Redirect(w, r, "/again", http.StatusFound)
		}))
		defer upstream.Close()

		assert.Equal("generated", run(upstream.URL))
		assert.Equal(maxUpstreamRedirects, hits)
	})
}

func TestUpstreamHistorySourceHeader(t *testing.T) {
	assert := assert2.New(t)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("Hello, from local!"))
	})

	sourceOf := func(rec *db.HistoryEntry) string {
		for _, h := range rec.Response.Headers {
			if strings.HasPrefix(strings.ToLower(h), strings.ToLower(ResponseHeaderSource)+":") {
				return strings.TrimSpace(h[strings.Index(h, ":")+1:])
			}
		}
		return ""
	}

	t.Run("an upstream that is itself Mockzilla does not mislabel the entry", func(t *testing.T) {
		// The upstream tags its own answer. Recording that verbatim used to
		// store `cache` on an entry this server served as `upstream`.
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(ResponseHeaderSource, ResponseHeaderSourceCache)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"from": "remote"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		CreateUpstreamRequestMiddleware(params)(handler).ServeHTTP(w, req)
		waitForAsync()

		rec := latestHistory(params)
		assert.NotNil(rec)
		assert.True(rec.Response.IsFromUpstream)
		assert.Equal(ResponseHeaderSourceUpstream, sourceOf(rec),
			"the recorded source must describe our answer, not the upstream's")
		// The upstream's other headers are still worth keeping.
		assert.Contains(rec.Response.Headers, "Content-Type: application/json")
	})

	t.Run("a fail-on response records its source too", func(t *testing.T) {
		upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error": "bad request"}`))
		}))
		defer upstreamServer.Close()

		w := NewBufferedResponseWriter()
		req := httptest.NewRequest(http.MethodGet, "/test/foo", nil)
		params := newLocalUpstreamParams(&config.ServiceConfig{
			Name: "test",
			BehaviorConfig: config.BehaviorConfig{Upstream: &config.UpstreamConfig{
				URL: upstreamServer.URL,
			}},
		})

		CreateUpstreamRequestMiddleware(params)(handler).ServeHTTP(w, req)
		waitForAsync()

		rec := latestHistory(params)
		assert.NotNil(rec)
		assert.Equal(http.StatusBadRequest, rec.Response.StatusCode)
		assert.Equal(ResponseHeaderSourceUpstream, sourceOf(rec))
	})
}
