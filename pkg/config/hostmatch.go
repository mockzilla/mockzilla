package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// ErrInvalidAllowHosts marks a bad upstream.allowHosts entry.
var ErrInvalidAllowHosts = errors.New("invalid upstream.allowHosts entry")

type hostPattern struct {
	raw      string
	name     string
	wildcard bool
	ip       netip.Addr
	port     int
}

// HostMatcher matches upstream hosts against the upstream.allowHosts patterns.
type HostMatcher struct {
	patterns []hostPattern
}

// ParseAllowHosts compiles upstream.allowHosts entries. An empty list gives a nil matcher.
func ParseAllowHosts(entries []string) (*HostMatcher, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	m := &HostMatcher{}
	for _, e := range entries {
		p, err := parseHostPattern(e)
		if err != nil {
			return nil, fmt.Errorf("%w %q: %s", ErrInvalidAllowHosts, e, err)
		}
		m.patterns = append(m.patterns, p)
	}
	return m, nil
}

func parseHostPattern(entry string) (hostPattern, error) {
	s := strings.TrimSpace(entry)
	if s == "" {
		return hostPattern{}, errors.New("empty entry")
	}
	if strings.ContainsAny(s, "/?#@\\ \t") {
		return hostPattern{}, errors.New("use a bare host or host:port, not a URL or path")
	}

	host, portStr := s, ""
	switch {
	case strings.HasPrefix(s, "["):
		end := strings.Index(s, "]")
		if end < 0 {
			return hostPattern{}, errors.New("missing ] in IPv6 address")
		}
		host, portStr = s[1:end], s[end+1:]
		if portStr != "" {
			if !strings.HasPrefix(portStr, ":") {
				return hostPattern{}, errors.New("unexpected text after ]")
			}
			portStr = portStr[1:]
			if portStr == "" {
				return hostPattern{}, errors.New("empty port")
			}
		}
		if ip, err := netip.ParseAddr(host); err != nil || !ip.Is6() {
			return hostPattern{}, errors.New("not an IPv6 address inside []")
		}
	case strings.Count(s, ":") == 1:
		i := strings.Index(s, ":")
		host, portStr = s[:i], s[i+1:]
		if portStr == "" {
			return hostPattern{}, errors.New("empty port")
		}
	case strings.Count(s, ":") > 1:
		if _, err := netip.ParseAddr(s); err != nil {
			return hostPattern{}, errors.New("IPv6 address with a port needs brackets, like [::1]:8080")
		}
	}

	p := hostPattern{raw: s}
	if portStr != "" {
		n, err := strconv.Atoi(portStr)
		if err != nil || n < 1 || n > 65535 {
			return hostPattern{}, fmt.Errorf("bad port %q", portStr)
		}
		p.port = n
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return hostPattern{}, errors.New("IPv6 zones are not supported")
		}
		p.ip = ip
		return p, nil
	}

	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if rest, ok := strings.CutPrefix(host, "*."); ok {
		if _, err := netip.ParseAddr(rest); err == nil {
			return hostPattern{}, errors.New("* cannot prefix an IP address")
		}
		p.wildcard = true
		host = rest
	}
	if err := checkHostName(host); err != nil {
		return hostPattern{}, err
	}
	p.name = host
	return p, nil
}

func checkHostName(h string) error {
	if h == "" {
		return errors.New("empty host")
	}
	if strings.Contains(h, "*") {
		return errors.New("* is only allowed as a leading *. label")
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" {
			return errors.New("empty label in host name")
		}
		for _, c := range label {
			ok := c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z'
			if !ok {
				return fmt.Errorf("character %q is not allowed in a host name", c)
			}
		}
	}
	return nil
}

// MatchURL reports whether the URL's host and port match a pattern.
func (m *HostMatcher) MatchURL(u *url.URL) bool {
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return m.Match(u.Hostname(), port)
}

// MatchAddr reports whether a host:port dial address matches a pattern.
func (m *HostMatcher) MatchAddr(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	return m.Match(host, port)
}

// Match reports whether host and port match a pattern. An empty port matches only patterns without one.
func (m *HostMatcher) Match(host, port string) bool {
	if m == nil {
		return false
	}
	n, _ := strconv.Atoi(port)
	ip, ipErr := netip.ParseAddr(host)
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, p := range m.patterns {
		if p.port != 0 && p.port != n {
			continue
		}
		switch {
		case p.ip.IsValid():
			if ipErr == nil && p.ip == ip {
				return true
			}
		case ipErr != nil && p.wildcard:
			if strings.HasSuffix(host, "."+p.name) {
				return true
			}
		case ipErr != nil:
			if host == p.name {
				return true
			}
		}
	}
	return false
}

// Key is a canonical form of the patterns, usable as a cache key.
func (m *HostMatcher) Key() string {
	if m == nil {
		return ""
	}
	parts := make([]string, len(m.patterns))
	for i, p := range m.patterns {
		parts[i] = p.raw
	}
	return strings.ToLower(strings.Join(parts, ","))
}
