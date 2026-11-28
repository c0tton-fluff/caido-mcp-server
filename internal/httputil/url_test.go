package httputil

import "testing"

func TestBuildURL_HTTPSDefaultPort(t *testing.T) {
	got := BuildURL(true, "example.com", 443, "/path", "")
	want := "https://example.com/path"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildURL_HTTPDefaultPort(t *testing.T) {
	got := BuildURL(false, "example.com", 80, "/", "")
	want := "http://example.com/"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildURL_NonDefaultPort(t *testing.T) {
	got := BuildURL(false, "example.com", 8080, "/api", "")
	want := "http://example.com:8080/api"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildURL_HTTPSNonDefaultPort(t *testing.T) {
	got := BuildURL(true, "example.com", 8443, "/secure", "")
	want := "https://example.com:8443/secure"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildURL_WithQuery(t *testing.T) {
	got := BuildURL(false, "example.com", 80, "/search", "q=test&page=1")
	want := "http://example.com/search?q=test&page=1"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildURL_EmptyQuery(t *testing.T) {
	got := BuildURL(true, "example.com", 443, "/", "")
	want := "https://example.com/"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBuildURL_IPv6(t *testing.T) {
	tests := []struct {
		name  string
		isTLS bool
		host  string
		port  int
		path  string
		query string
		want  string
	}{
		{"unbracketed default http", false, "::1", 80, "/", "", "http://[::1]/"},
		{"unbracketed default https", true, "2001:db8::1", 443, "/api", "", "https://[2001:db8::1]/api"},
		{"unbracketed non-default port", false, "::1", 8080, "/api", "k=v", "http://[::1]:8080/api?k=v"},
		{"unbracketed https non-default port", true, "2001:db8::1", 8443, "/s", "", "https://[2001:db8::1]:8443/s"},
		{"already bracketed default port", false, "[::1]", 80, "/", "", "http://[::1]/"},
		{"already bracketed non-default port", true, "[2001:db8::1]", 8443, "/", "", "https://[2001:db8::1]:8443/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := BuildURL(tt.isTLS, tt.host, tt.port, tt.path, tt.query); got != tt.want {
				t.Fatalf("BuildURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRequestURL_IPv6AndAbsoluteForm(t *testing.T) {
	tests := []struct {
		name   string
		host   string
		port   int
		useTLS bool
		raw    string
		want   string
	}{
		{
			name:   "ipv6 unbracketed non-default port",
			host:   "::1",
			port:   8080,
			useTLS: false,
			raw:    "GET /items?p=1 HTTP/1.1\r\nHost: [::1]:8080\r\n\r\n",
			want:   "http://[::1]:8080/items?p=1",
		},
		{
			name:   "ipv6 unbracketed default https port",
			host:   "2001:db8::1",
			port:   443,
			useTLS: true,
			raw:    "GET /secure HTTP/1.1\r\nHost: [2001:db8::1]\r\n\r\n",
			want:   "https://[2001:db8::1]/secure",
		},
		{
			name:   "ipv6 already bracketed non-default port",
			host:   "[::1]",
			port:   9000,
			useTLS: false,
			raw:    "GET /ok HTTP/1.1\r\nHost: [::1]:9000\r\n\r\n",
			want:   "http://[::1]:9000/ok",
		},
		{
			name:   "absolute-form http proxy target",
			host:   "proxy.local",
			port:   8080,
			useTLS: false,
			raw:    "GET http://target.example:9090/v1/users?a=1 HTTP/1.1\r\nHost: target.example:9090\r\n\r\n",
			want:   "http://target.example:9090/v1/users?a=1",
		},
		{
			name:   "absolute-form https proxy target",
			host:   "proxy.local",
			port:   8080,
			useTLS: false,
			raw:    "POST https://api.example.com/login HTTP/1.1\r\nHost: api.example.com\r\n\r\n",
			want:   "https://api.example.com/login",
		},
		{
			name:   "malformed absolute-form falls back cleanly",
			host:   "proxy.local",
			port:   8080,
			useTLS: false,
			raw:    "GET http:// HTTP/1.1\r\nHost: proxy.local\r\n\r\n",
			want:   "http://proxy.local:8080/",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RequestURL(tt.host, tt.port, tt.useTLS, tt.raw)
			if got == nil {
				t.Fatal("RequestURL returned nil")
			}
			if got.String() != tt.want {
				t.Fatalf("RequestURL() = %q, want %q", got.String(), tt.want)
			}
		})
	}
}
