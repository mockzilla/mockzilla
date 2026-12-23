package middleware

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/mockzilla/mockzilla/v2/pkg/config"
	"github.com/mockzilla/mockzilla/v2/pkg/db"
)

const upstreamErrorKey ctxKey = "upstreamError"

const upstreamOverrideKey ctxKey = "upstreamOverride"

// upstreamOverride is the X-Mockzilla-Upstream-Url header of a request.
// An empty url turns upstream off; a non-empty one only replaces an upstream that is already configured.
type upstreamOverride struct {
	url string
}

// applyUpstreamOverride returns the upstream to use for the request. It never mutates cfg.
func applyUpstreamOverride(req *http.Request, cfg *config.UpstreamConfig) *config.UpstreamConfig {
	o, ok := req.Context().Value(upstreamOverrideKey).(*upstreamOverride)
	if !ok || cfg == nil || cfg.URL == "" {
		return cfg
	}
	if o.url == "" {
		return nil
	}
	cp := *cfg
	cp.URL = o.url
	from, fromErr := url.Parse(cfg.URL)
	to, toErr := url.Parse(o.url)
	if fromErr != nil || toErr != nil || !isSafeForHeaders(from, to) {
		cp.Headers = nil
	}
	return &cp
}

// isSafeForHeaders reports whether headers meant for from may go to to:
// the host is the same, and https does not turn into http.
func isSafeForHeaders(from, to *url.URL) bool {
	isDowngrade := from.Scheme == "https" && to.Scheme != "https"
	return from.Hostname() != "" && lowerASCII(from.Host) == lowerASCII(to.Host) && !isDowngrade
}

// lowerASCII leaves other letters alone: strings.EqualFold and strings.ToLower take some of them for ASCII ones.
func lowerASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

const stickySourceTable = "sticky_source"

const maxUpstreamRedirects = 10

// GetUpstreamError returns the upstream error string stored in the request context, if any.
func GetUpstreamError(req *http.Request) string {
	if v, ok := req.Context().Value(upstreamErrorKey).(string); ok {
		return v
	}
	return ""
}

// upstreamHTTPError is returned when upstream responds with an error status code.
// It carries the status code and body/content-type so fail-on can forward the response to the client.
type upstreamHTTPError struct {
	StatusCode  int
	Body        string
	ContentType string
}

func (e *upstreamHTTPError) Error() string {
	return fmt.Sprintf("upstream response failed with status code %d, body: %s", e.StatusCode, e.Body)
}

// upstreamResponse holds the response data from an upstream service.
type upstreamResponse struct {
	Body        []byte
	ContentType string
	StatusCode  int
}

// CreateUpstreamRequestMiddleware returns a middleware that fetches data from an upstream service.
func CreateUpstreamRequestMiddleware(params *Params) func(http.Handler) http.Handler {
	log := params.Logger("upstream")

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			svcCfg := params.GetServiceConfig(req)
			cfg := svcCfg.GetUpstream(getEndpointPath(req, svcCfg.Name), req.Method)
			cfg = applyUpstreamOverride(req, cfg)
			if cfg == nil || cfg.URL == "" {
				next.ServeHTTP(w, req)
				return
			}

			reqLog := RequestLog(log, req)
			reqLog.Debug("Service has upstream service defined")

			if cfg.StickyTimeout > 0 {
				if _, ok := params.DB().Table(stickySourceTable).Get(req.Context(), svcCfg.Name); ok {
					reqLog.Info("Sticky source active, skipping upstream", "service", svcCfg.Name)
					next.ServeHTTP(w, req)
					return
				}
			}

			resp, err := getUpstreamResponse(log, svcCfg, cfg, params, req)

			// If an upstream service returns a successful response, write it and return immediately
			if err == nil && resp != nil {
				if cfg.StickyTimeout > 0 {
					params.DB().Table(stickySourceTable).Delete(req.Context(), svcCfg.Name)
				}
				cacheUpstreamResponse(params, svcCfg, req, resp.StatusCode, resp.ContentType, resp.Body)
				SetRequestIDHeader(w, req)
				SetDurationHeader(w, req)
				w.Header().Set(ResponseHeaderSource, ResponseHeaderSourceUpstream)
				if resp.ContentType != "" {
					w.Header().Set("Content-Type", resp.ContentType)
				}
				w.WriteHeader(resp.StatusCode)
				_, _ = w.Write(resp.Body)
				return
			}

			if err != nil {
				reqLog.Error("Error fetching upstream service", "url", cfg.URL, "error", err)

				// Check fail-on: return upstream error directly without generator fallback.
				// nil (omitted) = default (400); pointer to empty list = disabled.
				failOn := cfg.FailOn
				if failOn == nil {
					failOn = &config.DefaultFailOnStatus
				}
				var httpErr *upstreamHTTPError
				if len(*failOn) > 0 && errors.As(err, &httpErr) && failOn.Is(httpErr.StatusCode, httpErr.Body) {
					reqLog.Info("Upstream error matches fail-on, returning directly",
						"status", httpErr.StatusCode,
					)

					requestID := GetRequestID(req)
					duration := GetDuration(req)
					cacheUpstreamResponse(params, svcCfg, req, httpErr.StatusCode, httpErr.ContentType, []byte(httpErr.Body))
					if svcCfg.HistoryEnabled() {
						histReq := &db.HistoryRequest{
							Method:    req.Method,
							URL:       req.URL.String(),
							Headers:   historyHeaders(req.Header),
							RequestID: requestID,
						}
						histResp := &db.HistoryResponse{
							Body:           []byte(httpErr.Body),
							StatusCode:     httpErr.StatusCode,
							ContentType:    httpErr.ContentType,
							IsFromUpstream: true,
							Headers:        upstreamHistoryHeaders(nil),
							Duration:       duration,
						}
						params.transformHistory(svcCfg, histReq, histResp)
						resourcePath := GetResourcePath(req)

						safeWrite(log, func(ctx context.Context) {
							params.DB().History().Set(ctx, resourcePath, histReq, histResp)
						})
					}

					SetRequestIDHeader(w, req)
					SetDurationHeader(w, req)
					w.Header().Set(ResponseHeaderSource, ResponseHeaderSourceUpstream)
					if httpErr.ContentType != "" {
						w.Header().Set("Content-Type", httpErr.ContentType)
					}
					w.WriteHeader(httpErr.StatusCode)
					_, _ = w.Write([]byte(httpErr.Body))
					return
				}
			}

			// Proceed to the next handler if no upstream service matched
			if err != nil {
				if cfg.StickyTimeout > 0 {
					params.DB().Table(stickySourceTable).Set(req.Context(), svcCfg.Name, "generated", cfg.StickyTimeout)
				}
				ctx := context.WithValue(req.Context(), upstreamErrorKey, err.Error())
				req = req.WithContext(ctx)
			}
			next.ServeHTTP(w, req)
		})
	}
}

func getUpstreamResponse(log *slog.Logger, svcCfg *config.ServiceConfig, cfg *config.UpstreamConfig, params *Params, req *http.Request) (*upstreamResponse, error) {
	log = RequestLog(log, req)

	timeout := config.DefaultUpstreamTimeout
	if cfg.Timeout > 0 {
		timeout = cfg.Timeout
	}

	client := http.Client{
		Timeout:       timeout,
		Transport:     params.transport(),
		CheckRedirect: dropHeadersOffHost(cfg.Headers),
	}

	history := params.DB().History()
	resourcePrefix := "/" + svcCfg.Name
	recordHistory := svcCfg.HistoryEnabled()

	bodyBytes := readAndRestoreBody(req)

	outURL := fmt.Sprintf("%s/%s",
		strings.TrimSuffix(cfg.URL, "/"),
		strings.TrimPrefix(req.URL.Path[len(resourcePrefix):], "/"))

	if req.URL.RawQuery != "" {
		outURL += "?" + req.URL.RawQuery
	}

	log.Debug("Upstream request", "method", req.Method, "url", outURL)

	upReq, err := http.NewRequest(req.Method, outURL, bytes.NewBuffer(bodyBytes))
	if err != nil {
		log.Error("Failed to create request", "error", err)
		return nil, err
	}

	cleanUpstreamHeaders(req)

	for name, values := range req.Header {
		for _, value := range values {
			upReq.Header.Add(name, value)
		}
	}

	// Remove Accept-Encoding so Go's http.Transport handles decompression
	// transparently. When set explicitly, Transport skips auto-decompression
	// and io.ReadAll returns raw compressed bytes (e.g. gzip).
	upReq.Header.Del("Accept-Encoding")
	upReq.Header.Set("User-Agent", "Mockzilla/2.0")
	for name, value := range cfg.Headers {
		upReq.Header.Set(name, value)
	}

	log.Info("Upstream request", "method", upReq.Method, "url", upReq.URL.String())

	resp, err := client.Do(upReq)
	if err != nil {
		return nil, fmt.Errorf("error calling upstream service %s: %s", upReq.URL.String(), err)
	}

	statusCode := resp.StatusCode

	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("error reading response from upstream service %s: %s", upReq.URL, err)
	}

	if statusCode >= http.StatusBadRequest {
		return nil, &upstreamHTTPError{
			StatusCode:  statusCode,
			Body:        string(body),
			ContentType: resp.Header.Get("Content-Type"),
		}
	}

	log.Info("Received successful upstream response", "status", statusCode, "bytes", len(body))
	log.Debug("Upstream response body", "body", string(body))

	contentType := resp.Header.Get("Content-Type")

	if recordHistory {
		histReq := &db.HistoryRequest{
			Method:    req.Method,
			URL:       req.URL.String(),
			Body:      bodyBytes,
			Headers:   historyHeaders(req.Header),
			RequestID: GetRequestID(req),
		}
		histResp := &db.HistoryResponse{
			Body:           body,
			StatusCode:     statusCode,
			ContentType:    contentType,
			IsFromUpstream: true,
			UpstreamURL:    outURL,
			Headers:        upstreamHistoryHeaders(resp.Header),
			Duration:       GetDuration(req),
		}
		params.transformHistory(svcCfg, histReq, histResp)
		resourcePath := GetResourcePath(req)
		safeWrite(log, func(ctx context.Context) {
			history.Set(ctx, resourcePath, histReq, histResp)
		})
	}

	return &upstreamResponse{
		Body:        body,
		ContentType: contentType,
		StatusCode:  statusCode,
	}, nil
}

// dropHeadersOffHost follows redirects like net/http, but drops headers where isSafeForHeaders says no.
func dropHeadersOffHost(headers map[string]string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxUpstreamRedirects {
			return errTooManyUpstreamRedirects
		}
		if isSafeForHeaders(via[0].URL, req.URL) {
			return nil
		}

		for name := range headers {
			req.Header.Del(name)
		}
		return nil
	}
}

// upstreamHistoryHeaders snapshots an upstream response's headers for the
// history log, with X-Mockzilla-Source set to what we return to the client.
//
// The upstream sends its own headers, and when it is itself a Mockzilla it
// sends its own X-Mockzilla-Source: recording that verbatim produced entries
// tagged `cache` or `generated` for a response this server served as
// `upstream`, contradicting IsFromUpstream on the same entry. Everywhere else
// the field describes our own answer, so it does here too.
func upstreamHistoryHeaders(h http.Header) []string {
	snapshot := make(http.Header, len(h)+1)
	for k, v := range h {
		snapshot[k] = v
	}
	snapshot.Set(ResponseHeaderSource, ResponseHeaderSourceUpstream)
	return db.FlattenHeaders(snapshot)
}

// cleanUpstreamHeaders removes internal X-Mockzilla-* headers from the request
// before forwarding to upstream, even when listed. When X-Mockzilla-Upstream-Headers
// is present, only the listed headers are kept (all others are removed).
func cleanUpstreamHeaders(req *http.Request) {
	allowList := req.Header.Get(headerPrefix + headerUpstreamHeaders)

	if allowList == "" {
		dropBrowserHeaders(req)
	}

	var allowed map[string]struct{}
	if allowList != "" {
		allowed = parseUpstreamHeadersList(allowList)
	}

	for name := range req.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(name), headerPrefix) {
			req.Header.Del(name)
			continue
		}
		if allowed != nil {
			if _, ok := allowed[http.CanonicalHeaderKey(name)]; !ok {
				req.Header.Del(name)
			}
		}
	}
}

// parseUpstreamHeadersList parses a comma-separated list of header names
// into a set of canonical header keys.
func parseUpstreamHeadersList(value string) map[string]struct{} {
	allowed := make(map[string]struct{})
	for _, name := range strings.Split(value, ",") {
		name = strings.TrimSpace(name)
		if name != "" {
			allowed[http.CanonicalHeaderKey(name)] = struct{}{}
		}
	}
	return allowed
}
