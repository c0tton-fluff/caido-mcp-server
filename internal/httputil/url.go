package httputil

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// DefaultPort returns the default TCP port for an HTTP(S) connection:
// 443 when TLS is used, 80 otherwise.
func DefaultPort(useTLS bool) int {
	if useTLS {
		return 443
	}
	return 80
}

// formatHostPort formats host and port for use in a URL authority, wrapping
// IPv6 literals in brackets and appending the port only when it is non-zero
// and non-default for the scheme.
func formatHostPort(host string, port int, isTLS bool) string {
	bare := host
	if strings.HasPrefix(bare, "[") && strings.HasSuffix(bare, "]") {
		bare = bare[1 : len(bare)-1]
	}
	if port != 0 && port != DefaultPort(isTLS) {
		return net.JoinHostPort(bare, strconv.Itoa(port))
	}
	if strings.Contains(bare, ":") {
		return "[" + bare + "]"
	}
	return bare
}

// RequestURL synthesizes the *url.URL targeted by a raw HTTP request,
// used for RFC 6265 cookie matching against the session jar.
func RequestURL(host string, port int, useTLS bool, raw string) *url.URL {
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	hostHeader := formatHostPort(host, port, useTLS)
	target := ExtractPath(raw)
	lowerTarget := strings.ToLower(target)
	if strings.HasPrefix(lowerTarget, "http://") || strings.HasPrefix(lowerTarget, "https://") {
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			return u
		}
		return &url.URL{Scheme: scheme, Host: hostHeader, Path: "/"}
	}
	u, err := url.Parse(scheme + "://" + hostHeader + target)
	if err != nil {
		return &url.URL{Scheme: scheme, Host: hostHeader, Path: "/"}
	}
	return u
}

func BuildURL(
	isTLS bool, host string, port int, path, query string,
) string {
	scheme := "http"
	if isTLS {
		scheme = "https"
	}
	u := fmt.Sprintf("%s://%s%s", scheme, formatHostPort(host, port, isTLS), path)
	if query != "" {
		u += "?" + query
	}
	return u
}
