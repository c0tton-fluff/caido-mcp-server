package httputil

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestParseBase64_EmptyInput(t *testing.T) {
	result := ParseBase64("", true, true, 0, 0)
	if result != nil {
		t.Fatal("expected nil for empty input")
	}
}

func TestParseBase64_InvalidBase64(t *testing.T) {
	result := ParseBase64("not-valid-base64!!!", true, true, 0, 0)
	if result != nil {
		t.Fatal("expected nil for invalid base64")
	}
}

func TestParseBase64_HeadersOnly(t *testing.T) {
	raw := "GET / HTTP/1.1\r\nHost: example.com\r\nAccept: */*\r\n\r\nsome body"
	encoded := base64.StdEncoding.EncodeToString([]byte(raw))

	result := ParseBase64(encoded, true, false, 0, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
		return
	}
	if result.FirstLine != "GET / HTTP/1.1" {
		t.Fatalf("unexpected first line: %q", result.FirstLine)
	}
	if len(result.Headers) != 2 {
		t.Fatalf("expected 2 headers, got %d", len(result.Headers))
	}
	if result.Headers[0].Name != "Host" ||
		result.Headers[0].Value != "example.com" {
		t.Fatalf("unexpected header[0]: %+v", result.Headers[0])
	}
	if result.Body != "" {
		t.Fatalf("expected empty body, got %q", result.Body)
	}
	if result.BodySize != 9 {
		t.Fatalf("expected bodySize 9, got %d", result.BodySize)
	}
}

func TestParseRaw_BodyTruncation(t *testing.T) {
	raw := []byte(
		"HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\n" +
			"abcdefghij",
	)
	result := ParseRaw(raw, false, true, 0, 5)
	if result == nil {
		t.Fatal("expected non-nil result")
		return
	}
	if result.Body != "abcde" {
		t.Fatalf("expected truncated body %q, got %q", "abcde", result.Body)
	}
	if !result.Truncated {
		t.Fatal("expected Truncated=true")
	}
	if result.BodySize != 10 {
		t.Fatalf("expected bodySize 10, got %d", result.BodySize)
	}
}

func TestParseRaw_BodyOffset(t *testing.T) {
	raw := []byte("HTTP/1.1 200 OK\r\n\r\nabcdefghij")
	result := ParseRaw(raw, false, true, 3, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
		return
	}
	if result.Body != "defghij" {
		t.Fatalf("expected body %q, got %q", "defghij", result.Body)
	}
	if result.BodySize != 10 {
		t.Fatalf("expected bodySize 10, got %d", result.BodySize)
	}
}

func TestParseRaw_BodyOffsetBeyondLength(t *testing.T) {
	raw := []byte("HTTP/1.1 200 OK\r\n\r\nabc")
	result := ParseRaw(raw, false, true, 100, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
		return
	}
	if result.Body != "" {
		t.Fatalf("expected empty body, got %q", result.Body)
	}
}

func TestParseRaw_DuplicateHeaders(t *testing.T) {
	raw := []byte(
		"HTTP/1.1 200 OK\r\n" +
			"Set-Cookie: a=1\r\n" +
			"Set-Cookie: b=2\r\n" +
			"Content-Type: text/html\r\n" +
			"\r\n",
	)
	result := ParseRaw(raw, true, false, 0, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
		return
	}

	cookieCount := 0
	for _, h := range result.Headers {
		if h.Name == "Set-Cookie" {
			cookieCount++
		}
	}
	if cookieCount != 2 {
		t.Fatalf(
			"expected 2 Set-Cookie headers, got %d; headers: %+v",
			cookieCount, result.Headers,
		)
	}
}

func TestParseRaw_SensitiveHeaderRedaction(t *testing.T) {
	// This asserts redaction is ON, which depends on
	// CAIDO_ALLOW_SENSITIVE_HEADERS being falsy. Pin it rather than
	// inheriting the developer's or CI's environment: a shell exporting
	// the opt-out turned this security test into a false failure.
	t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "")

	raw := []byte(
		"GET / HTTP/1.1\r\n" +
			"Host: example.com\r\n" +
			"Authorization: Bearer secret-token\r\n" +
			"Cookie: session=abc123\r\n" +
			"X-Api-Key: key-456\r\n" +
			"Content-Type: text/html\r\n" +
			"\r\n",
	)
	result := ParseRaw(raw, true, false, 0, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
		return
	}

	expects := map[string]string{
		"Host":          "example.com",
		"Authorization": "[REDACTED]",
		"Cookie":        "[REDACTED]",
		"X-Api-Key":     "[REDACTED]",
		"Content-Type":  "text/html",
	}

	for _, h := range result.Headers {
		want, ok := expects[h.Name]
		if !ok {
			t.Fatalf("unexpected header: %s", h.Name)
		}
		if h.Value != want {
			t.Fatalf(
				"header %s: want %q, got %q",
				h.Name, want, h.Value,
			)
		}
	}
}

func TestParseRaw_SensitiveHeadersAllowedWhenOptedIn(t *testing.T) {
	t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "1")
	raw := []byte(
		"GET / HTTP/1.1\r\n" +
			"Host: example.com\r\n" +
			"Authorization: Bearer secret-token\r\n" +
			"Cookie: session=abc123\r\n" +
			"X-Api-Key: key-456\r\n" +
			"Content-Type: text/html\r\n" +
			"\r\n",
	)
	result := ParseRaw(raw, true, false, 0, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
		return
	}

	expects := map[string]string{
		"Host":          "example.com",
		"Authorization": "Bearer secret-token",
		"Cookie":        "session=abc123",
		"X-Api-Key":     "key-456",
		"Content-Type":  "text/html",
	}

	for _, h := range result.Headers {
		want, ok := expects[h.Name]
		if !ok {
			t.Fatalf("unexpected header: %s", h.Name)
		}
		if h.Value != want {
			t.Fatalf(
				"header %s: want %q, got %q",
				h.Name, want, h.Value,
			)
		}
	}
}

func TestParseRaw_SensitiveHeadersRedactedOnInvalidOptIn(t *testing.T) {
	// An unparseable CAIDO_ALLOW_SENSITIVE_HEADERS must fail safe: keep redaction.
	t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "definitely-not-a-bool")
	raw := []byte(
		"GET / HTTP/1.1\r\n" +
			"Authorization: Bearer secret-token\r\n" +
			"\r\n",
	)
	result := ParseRaw(raw, true, false, 0, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
		return
	}
	for _, h := range result.Headers {
		if h.Name == "Authorization" && h.Value != "[REDACTED]" {
			t.Fatalf(
				"Authorization: want %q, got %q",
				"[REDACTED]", h.Value,
			)
		}
	}
}

func TestParseRaw_FirstLine(t *testing.T) {
	raw := []byte("POST /api HTTP/1.1\r\nHost: test.com\r\n\r\n")
	result := ParseRaw(raw, true, false, 0, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
		return
	}
	if result.FirstLine != "POST /api HTTP/1.1" {
		t.Fatalf("unexpected first line: %q", result.FirstLine)
	}
}

func TestSplitHeadersBody(t *testing.T) {
	tests := []struct {
		name        string
		raw         string
		wantHeaders string
		wantBody    string
		wantFound   bool
	}{
		{
			name:        "crlf delimiter",
			raw:         "GET / HTTP/1.1\r\nHost: a\r\n\r\nhello",
			wantHeaders: "GET / HTTP/1.1\r\nHost: a",
			wantBody:    "hello",
			wantFound:   true,
		},
		{
			name:        "bare lf delimiter",
			raw:         "GET / HTTP/1.1\nHost: a\n\nhello",
			wantHeaders: "GET / HTTP/1.1\nHost: a",
			wantBody:    "hello",
			wantFound:   true,
		},
		{
			name:        "bare lf headers with crlf blank line in body",
			raw:         "POST / HTTP/1.1\nHost: a\n\npart1\r\n\r\npart2",
			wantHeaders: "POST / HTTP/1.1\nHost: a",
			wantBody:    "part1\r\n\r\npart2",
			wantFound:   true,
		},
		{
			name:        "crlf headers with lf blank line in body",
			raw:         "POST / HTTP/1.1\r\nHost: a\r\n\r\npart1\n\npart2",
			wantHeaders: "POST / HTTP/1.1\r\nHost: a",
			wantBody:    "part1\n\npart2",
			wantFound:   true,
		},
		{
			name:        "empty body after delimiter",
			raw:         "GET / HTTP/1.1\r\nHost: a\r\n\r\n",
			wantHeaders: "GET / HTTP/1.1\r\nHost: a",
			wantBody:    "",
			wantFound:   true,
		},
		{
			name:        "no delimiter",
			raw:         "GET / HTTP/1.1\r\nHost: a",
			wantHeaders: "GET / HTTP/1.1\r\nHost: a",
			wantBody:    "",
			wantFound:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			headers, body, found := SplitHeadersBody([]byte(tt.raw))
			if found != tt.wantFound {
				t.Fatalf("found = %v, want %v", found, tt.wantFound)
			}
			if !bytes.Equal(headers, []byte(tt.wantHeaders)) {
				t.Errorf("headers = %q, want %q", headers, tt.wantHeaders)
			}
			if !tt.wantFound {
				if body != nil {
					t.Errorf("expected nil body when not found, got %q", body)
				}
				return
			}
			if !bytes.Equal(body, []byte(tt.wantBody)) {
				t.Errorf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}
}

func TestParseRaw_BareLFMessage(t *testing.T) {
	raw := []byte(
		"POST /submit HTTP/1.1\n" +
			"Host: example.com\n" +
			"Content-Type: text/plain\n" +
			"\n" +
			"line1\r\n\r\nline2",
	)
	result := ParseRaw(raw, true, true, 0, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.FirstLine != "POST /submit HTTP/1.1" {
		t.Errorf("FirstLine = %q, want %q", result.FirstLine, "POST /submit HTTP/1.1")
	}
	if len(result.Headers) != 2 {
		t.Fatalf("expected 2 headers, got %d: %+v", len(result.Headers), result.Headers)
	}
	wantBody := "line1\r\n\r\nline2"
	if result.Body != wantBody {
		t.Errorf("Body = %q, want %q", result.Body, wantBody)
	}
	if result.BodySize != len(wantBody) {
		t.Errorf("BodySize = %d, want %d", result.BodySize, len(wantBody))
	}
}

func TestParseRaw_ExpandedSensitiveHeadersRedacted(t *testing.T) {
	t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "")

	newHeaders := []string{
		"X-Amz-Security-Token",
		"X-Access-Token",
		"X-Session-Token",
		"Private-Token",
		"Api-Key",
		"X-Secret-Key",
		"X-Functions-Key",
	}

	var raw bytes.Buffer
	raw.WriteString("GET / HTTP/1.1\r\nHost: example.com\r\n")
	for _, h := range newHeaders {
		raw.WriteString(h + ": super-secret-value\r\n")
	}
	raw.WriteString("\r\n")

	result := ParseRaw(raw.Bytes(), true, false, 0, 0)
	if result == nil {
		t.Fatal("expected non-nil result")
	}

	got := make(map[string]string, len(result.Headers))
	for _, h := range result.Headers {
		got[h.Name] = h.Value
	}
	if got["Host"] != "example.com" {
		t.Errorf("Host = %q, want example.com", got["Host"])
	}
	for _, h := range newHeaders {
		if got[h] != Redacted {
			t.Errorf("header %s = %q, want %q", h, got[h], Redacted)
		}
	}
}
