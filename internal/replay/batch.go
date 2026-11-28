package replay

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
	caido "github.com/caido-community/sdk-go"
)

// Batch concurrency bounds: how many replay sessions RunBatch drives at
// once when the caller gives none, and the most it will ever use.
const (
	defaultBatchConcurrency = 5
	maxBatchConcurrency     = 20
)

// BatchRequest is a single request in a batch.
type BatchRequest struct {
	Label     string
	Raw       string // raw HTTP, will be CRLF-normalized
	Host      string // override Host header
	Port      int    // override port
	TLS       *bool  // override TLS (default true)
	SessionID string // cookie jar key; empty = no cookie jar
}

// BatchResult is the result of a single request in a batch.
type BatchResult struct {
	Label       string                  `json:"label"`
	StatusCode  int                     `json:"statusCode,omitempty"`
	RoundtripMs int                     `json:"roundtripMs,omitempty"`
	Request     *httputil.ParsedMessage `json:"request,omitempty"`
	Response    *httputil.ParsedMessage `json:"response,omitempty"`
	Error       string                  `json:"error,omitempty"`
	// FullResponseBody holds the untruncated response body bytes decoded
	// once from resp.Raw so callers can inspect fingerprints and markers
	// beyond bodyLimit without re-decoding. Excluded from JSON output.
	FullResponseBody []byte `json:"-"`
	// RawSetCookieNames holds cookie names extracted from the unredacted
	// response headers so callers can populate Fingerprint.SetCookies even
	// under default sensitive-header redaction. Excluded from JSON output.
	RawSetCookieNames []string `json:"-"`
}

// RunBatch sends N requests in parallel through Caido's Replay API.
// It creates a session pool, dispatches each request to its own
// session, polls for results, and returns them in order.
func RunBatch(
	ctx context.Context,
	client *caido.Client,
	requests []BatchRequest,
	concurrency int,
	bodyLimit int,
) []BatchResult {
	if concurrency < 1 {
		concurrency = defaultBatchConcurrency
	}
	concurrency = min(concurrency, maxBatchConcurrency)
	if bodyLimit <= 0 {
		bodyLimit = httputil.DefaultBodyLimit
	}

	n := len(requests)
	if n == 0 {
		return nil
	}

	// Cap concurrency to request count.
	poolSize := min(concurrency, n)

	// Create session pool. If this fails, return all errors.
	pool, err := NewSessionPool(ctx, client, poolSize)
	if err != nil {
		results := make([]BatchResult, n)
		for i := range results {
			results[i] = BatchResult{
				Label: requests[i].Label,
				Error: fmt.Sprintf("session pool: %v", err),
			}
		}
		return results
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		pool.Cleanup(cctx)
	}()

	results := make([]BatchResult, n)
	var wg sync.WaitGroup

	for i, req := range requests {
		wg.Add(1)
		go func(idx int, br BatchRequest) {
			defer wg.Done()
			results[idx] = executeSingle(
				ctx, client, pool, br, bodyLimit,
			)
		}(i, req)
	}

	wg.Wait()
	return results
}

func executeSingle(
	ctx context.Context,
	client *caido.Client,
	pool *SessionPool,
	br BatchRequest,
	bodyLimit int,
) BatchResult {
	result := BatchResult{Label: br.Label}

	// Acquire a concurrency slot.
	if err := pool.Acquire(ctx); err != nil {
		result.Error = fmt.Sprintf("acquire slot: %v", err)
		return result
	}
	defer pool.Release()

	// Normalize raw request.
	raw := httputil.NormalizeCRLF(br.Raw)

	// Resolve host.
	host := br.Host
	if host == "" {
		host = httputil.ParseHostHeader(br.Raw)
	}
	if host == "" {
		result.Error = "host required (provide in input or Host header)"
		return result
	}

	port := br.Port
	if h, p, splitErr := net.SplitHostPort(host); splitErr == nil {
		host = h
		if port == 0 {
			if pv, convErr := strconv.Atoi(p); convErr == nil {
				port = pv
			}
		}
	}

	// Checked per request, after the host is final: one refused target
	// fails that item and the rest of the batch still runs.
	if err := CheckTarget(ctx, client, host); err != nil {
		result.Error = err.Error()
		return result
	}

	useTLS := true
	if br.TLS != nil {
		useTLS = *br.TLS
	}
	if port == 0 {
		port = httputil.DefaultPort(useTLS)
	}

	// Cookie jar: inject session cookies when a session ID is provided
	// and the raw request does not already carry a Cookie header.
	if br.SessionID != "" {
		reqURL := httputil.RequestURL(host, port, useTLS, raw)
		if !httputil.HasHeader(raw, "Cookie") {
			cookies := DefaultCookieStore().Cookies(br.SessionID, reqURL)
			if len(cookies) > 0 {
				raw = httputil.InjectHeader(
					raw, "Cookie", httputil.BuildCookieHeader(cookies),
				)
			}
		}
	}

	// Create a session seeded with this request (0.57: a fresh session
	// has the request as its sole entry, ready to send) and start it.
	conn := caido.ReplayConnection{Host: host, Port: port, IsTLS: useTLS}
	rawB64 := base64.StdEncoding.EncodeToString([]byte(raw))
	sessionID, _, err := client.Replay.CreateSessionWithRaw(ctx, conn, rawB64)
	if err != nil {
		result.Error = fmt.Sprintf("create session: %v", err)
		return result
	}
	pool.Track(sessionID)

	if _, err := client.Replay.StartTask(ctx, sessionID); err != nil {
		result.Error = fmt.Sprintf("send: %v", err)
		return result
	}

	// Poll for response with a per-request timeout.
	pollCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	entry, err := PollForEntry(pollCtx, client, sessionID, "")
	if err != nil {
		result.Error = fmt.Sprintf("poll: %v", err)
		return result
	}

	if entry.Request != nil {
		result.Request = httputil.ParseBase64(
			entry.Request.Raw, true, false, 0, 0,
		)
		if entry.Request.Response != nil {
			resp := entry.Request.Response
			result.StatusCode = resp.StatusCode
			result.RoundtripMs = resp.RoundtripTime
			if resp.Raw != "" {
				if rawDecoded, rawErr := base64.StdEncoding.DecodeString(resp.Raw); rawErr == nil {
					result.Response = httputil.ParseRaw(
						rawDecoded, true, true, 0, bodyLimit,
					)
					_, fullBody, _ := httputil.SplitHeadersBody(rawDecoded)
					result.FullResponseBody = fullBody

					setCookies := httputil.ExtractRawSetCookies(rawDecoded)
					if len(setCookies) > 0 {
						names := make([]string, 0, len(setCookies))
						for _, c := range setCookies {
							if c != nil && c.Name != "" {
								names = append(names, c.Name)
							}
						}
						result.RawSetCookieNames = names
						// Persist Set-Cookie back into the session jar.
						if br.SessionID != "" {
							reqURL := httputil.RequestURL(host, port, useTLS, raw)
							_ = DefaultCookieStore().SetCookies(
								br.SessionID, reqURL, setCookies,
							)
						}
					}
				}
			}
		}
	}

	return result
}
