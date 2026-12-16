package sekai

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"haruki-cloud/internal/core/upstreamerr"
	renderregion "haruki-cloud/internal/pjsk/region"
)

// ErrInvalidPathParam is returned, before any request is sent, when a value
// that becomes a path segment of an upstream URL is not of the expected
// shape: a server that is not a game region, a non-numeric id, an image path
// with dot segments. Every such error is also classified as KindRejected for
// the client's service.
var ErrInvalidPathParam = errors.New("sekai client: invalid upstream path parameter")

const (
	maxNumericPathParamLen = 20
	maxTokenPathParamLen   = 128
	maxSubPathLen          = 512
)

func invalidPathParam(service upstreamerr.Service, name string) error {
	return upstreamerr.Tag(service, upstreamerr.KindRejected, "", fmt.Errorf("%w: %s", ErrInvalidPathParam, name))
}

// serverPathSegment returns the escaped path segment for server, which must
// be one of the game regions.
func serverPathSegment(service upstreamerr.Service, server string) (string, error) {
	parsed, err := renderregion.Parse(server)
	if err != nil {
		return "", invalidPathParam(service, "server")
	}
	return url.PathEscape(parsed.String()), nil
}

// numericPathSegment returns value as a path segment when it is a non-empty
// run of ASCII digits (surrounding space ignored).
func numericPathSegment(service upstreamerr.Service, name, value string) (string, error) {
	value = strings.TrimSpace(value)
	if !isASCIIDigits(value, maxNumericPathParamLen) {
		return "", invalidPathParam(service, name)
	}
	return url.PathEscape(value), nil
}

// tokenPathSegment returns value as a path segment when it consists only of
// ASCII letters, digits, '-' and '_' (an opaque id such as a Toolbox event
// id).
func tokenPathSegment(service upstreamerr.Service, name, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxTokenPathParamLen {
		return "", invalidPathParam(service, name)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		switch {
		case ch >= '0' && ch <= '9', ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch == '-', ch == '_':
		default:
			return "", invalidPathParam(service, name)
		}
	}
	return url.PathEscape(value), nil
}

// subPathSegments returns value, a relative path of one or more segments
// such as "12345/6", with every segment escaped. Leading slashes are
// dropped; an empty segment, "." or ".." is refused so the value cannot
// leave the URL prefix it is appended to.
func subPathSegments(service upstreamerr.Service, name, value string) (string, error) {
	value = strings.TrimLeft(value, "/")
	if value == "" || len(value) > maxSubPathLen {
		return "", invalidPathParam(service, name)
	}
	segments := strings.Split(value, "/")
	for i, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return "", invalidPathParam(service, name)
		}
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/"), nil
}

func isASCIIDigits(value string, maxLen int) bool {
	if value == "" || len(value) > maxLen {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}
