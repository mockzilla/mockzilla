package middleware

import "errors"

// Upstream refusals. None matches fail-on, so a refused call falls back to the generator.
var (
	errUpstreamAddressNotAllowed = errors.New("upstream address not allowed")
	errUpstreamHostNotAllowed    = errors.New("upstream host not allowed")
	errTooManyUpstreamRedirects  = errors.New("too many upstream redirects")
)
