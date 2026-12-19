package config

import (
	"errors"

	"github.com/mockzilla/mockzilla/v2/internal/envfilter"
)

// ErrInvalidAllowHosts marks a bad upstream.allowHosts entry.
var ErrInvalidAllowHosts = errors.New("invalid upstream.allowHosts entry")

// ErrInvalidEnv marks environment values that could not be parsed.
// The config returned with it is usable: the file's settings are kept and
// every value that did parse is applied.
var ErrInvalidEnv = envfilter.ErrInvalid

// Reasons an allowHosts entry is refused, wrapped under ErrInvalidAllowHosts.
var (
	errEmptyEntry           = errors.New("empty entry")
	errNotBareHost          = errors.New("use a bare host or host:port, not a URL or path")
	errMissingBracket       = errors.New("missing ] in IPv6 address")
	errTextAfterBracket     = errors.New("unexpected text after ]")
	errEmptyPort            = errors.New("empty port")
	errNotIPv6InBrackets    = errors.New("not an IPv6 address inside []")
	errIPv6NeedsBrackets    = errors.New("IPv6 address with a port needs brackets, like [::1]:8080")
	errBadPort              = errors.New("bad port")
	errIPv6Zone             = errors.New("IPv6 zones are not supported")
	errWildcardIP           = errors.New("* cannot prefix an IP address")
	errEmptyHost            = errors.New("empty host")
	errWildcardPlacement    = errors.New("* is only allowed as a leading *. label")
	errEmptyLabel           = errors.New("empty label in host name")
	errBadHostNameCharacter = errors.New("character not allowed in a host name")
)
