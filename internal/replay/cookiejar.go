package replay

import (
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// CookieInfo holds RFC 6265 cookie metadata without exposing the cookie value.
type CookieInfo struct {
	Name     string
	ValueLen int
	Domain   string
	Path     string
	Secure   bool
	HTTPOnly bool
}

type cookieMeta struct {
	domain   string
	hostOnly bool
	path     string
	secure   bool
	httpOnly bool
}

type sessionJar struct {
	jar  http.CookieJar
	meta map[string][]cookieMeta // keyed by cookie Name
}

// SessionCookieStore tracks per-replay-session cookie jars in memory.
// Each session ID maps to an isolated http.CookieJar that follows
// RFC 6265 domain/path matching via the standard library, alongside the
// cookie attributes that net/http/cookiejar does not expose on Cookies(u).
type SessionCookieStore struct {
	mu   sync.Mutex
	jars map[string]*sessionJar
}

// NewSessionCookieStore returns an empty store ready for use.
func NewSessionCookieStore() *SessionCookieStore {
	return &SessionCookieStore{jars: make(map[string]*sessionJar)}
}

func (s *SessionCookieStore) getOrCreateLocked(sessionID string) (*sessionJar, error) {
	if sj, ok := s.jars[sessionID]; ok {
		return sj, nil
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}
	sj := &sessionJar{
		jar:  jar,
		meta: make(map[string][]cookieMeta),
	}
	s.jars[sessionID] = sj
	return sj, nil
}

// GetJar returns the existing jar for sessionID or lazily creates one.
func (s *SessionCookieStore) GetJar(sessionID string) (http.CookieJar, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sj, err := s.getOrCreateLocked(sessionID)
	if err != nil {
		return nil, err
	}
	return sj.jar, nil
}

// Cookies returns cookies that match u for sessionID. Returns nil when
// the session has no jar yet.
func (s *SessionCookieStore) Cookies(sessionID string, u *url.URL) []*http.Cookie {
	if u == nil {
		return nil
	}
	s.mu.Lock()
	sj, ok := s.jars[sessionID]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	return sj.jar.Cookies(u)
}

// CookiesWithMeta returns RFC 6265-matched cookies for sessionID and u,
// enriched with the Domain, Path, Secure, and HTTPOnly attributes recorded
// when SetCookies stored them. Returns nil when the session has no jar or no
// cookies match u.
func (s *SessionCookieStore) CookiesWithMeta(sessionID string, u *url.URL) []CookieInfo {
	if u == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sj, ok := s.jars[sessionID]
	if !ok {
		return nil
	}
	matched := sj.jar.Cookies(u)
	if len(matched) == 0 {
		return nil
	}

	candidatesByName := make(map[string][]cookieMeta)
	usedByName := make(map[string]int)
	out := make([]CookieInfo, 0, len(matched))
	for _, c := range matched {
		if c == nil {
			continue
		}
		info := CookieInfo{
			Name:     c.Name,
			ValueLen: len(c.Value),
		}
		cands, cached := candidatesByName[c.Name]
		if !cached {
			for _, m := range sj.meta[c.Name] {
				if metaMatchesURL(m, u) {
					cands = append(cands, m)
				}
			}
			// Match net/http/cookiejar's RFC 6265 Section 5.4 ordering:
			// cookies with longer paths appear first.
			slices.SortStableFunc(cands, func(a, b cookieMeta) int {
				return len(b.path) - len(a.path)
			})
			candidatesByName[c.Name] = cands
		}
		idx := usedByName[c.Name]
		if idx < len(cands) {
			m := cands[idx]
			usedByName[c.Name] = idx + 1
			info.Domain = m.domain
			info.Path = m.path
			info.Secure = m.secure
			info.HTTPOnly = m.httpOnly
		}
		out = append(out, info)
	}
	return out
}

// SetCookies merges cookies into the jar for sessionID, creating it if
// needed. Cookies that fail RFC 6265 attribute checks are silently
// dropped by the underlying jar.
func (s *SessionCookieStore) SetCookies(
	sessionID string, u *url.URL, cookies []*http.Cookie,
) error {
	if u == nil || len(cookies) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sj, err := s.getOrCreateLocked(sessionID)
	if err != nil {
		return err
	}
	sj.jar.SetCookies(u, cookies)
	recordMeta(sj, u, cookies)
	return nil
}

// Clear deletes the jar for sessionID. Returns true when a jar was
// removed and false when nothing was tracked for that session.
func (s *SessionCookieStore) Clear(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jars[sessionID]; !ok {
		return false
	}
	delete(s.jars, sessionID)
	return true
}

// ClearAll removes every tracked session cookie jar and its metadata.
func (s *SessionCookieStore) ClearAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jars = make(map[string]*sessionJar)
}

// Copy makes to start with from's cookies. net/http/cookiejar cannot
// enumerate its contents, so the jar and its metadata are shared by
// reference: later Set-Cookie on either ID is visible to both until
// Clear(from) drops the old key. A no-op when from has no jar.
func (s *SessionCookieStore) Copy(from, to string) {
	if from == to {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sj, ok := s.jars[from]; ok {
		s.jars[to] = sj
	}
}

// Has reports whether sessionID has any tracked jar (cookies may still
// be empty if the jar was created and immediately read).
func (s *SessionCookieStore) Has(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.jars[sessionID]
	return ok
}

func recordMeta(sj *sessionJar, u *url.URL, cookies []*http.Cookie) {
	now := time.Now()
	reqHost := u.Hostname()
	for _, c := range cookies {
		if c == nil || c.Name == "" {
			continue
		}
		domain, hostOnly, ok := canonicalCookieDomain(reqHost, c.Domain)
		if !ok {
			continue
		}
		path := effectiveCookiePath(u, c.Path)
		expired := c.MaxAge < 0 || (!c.Expires.IsZero() && !c.Expires.After(now))

		list := sj.meta[c.Name]
		idx := -1
		for i, existing := range list {
			if existing.domain == domain && existing.path == path {
				idx = i
				break
			}
		}
		if expired {
			if idx >= 0 {
				list = slices.Delete(list, idx, idx+1)
				if len(list) == 0 {
					delete(sj.meta, c.Name)
				} else {
					sj.meta[c.Name] = list
				}
			}
			continue
		}
		entry := cookieMeta{
			domain:   domain,
			hostOnly: hostOnly,
			path:     path,
			secure:   c.Secure,
			httpOnly: c.HttpOnly,
		}
		if idx >= 0 {
			list[idx] = entry
		} else {
			sj.meta[c.Name] = append(list, entry)
		}
	}
}

func canonicalCookieDomain(reqHost, cookieDomain string) (domain string, hostOnly, ok bool) {
	host := strings.ToLower(reqHost)
	if host == "" {
		return "", false, false
	}
	trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cookieDomain)), ".")
	if trimmed == "" {
		return host, true, true
	}
	if host != trimmed && !strings.HasSuffix(host, "."+trimmed) {
		return "", false, false
	}
	return trimmed, false, true
}

func effectiveCookiePath(u *url.URL, cookiePath string) string {
	if cookiePath != "" && cookiePath[0] == '/' {
		return cookiePath
	}
	p := u.Path
	if p == "" || p[0] != '/' {
		return "/"
	}
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return "/"
}

func metaMatchesURL(m cookieMeta, u *url.URL) bool {
	if m.secure && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	reqHost := strings.ToLower(u.Hostname())
	if m.hostOnly {
		if reqHost != m.domain {
			return false
		}
	} else {
		if reqHost != m.domain && !strings.HasSuffix(reqHost, "."+m.domain) {
			return false
		}
	}
	reqPath := u.Path
	if reqPath == "" {
		reqPath = "/"
	}
	if reqPath == m.path {
		return true
	}
	return strings.HasPrefix(reqPath, m.path) &&
		(strings.HasSuffix(m.path, "/") || reqPath[len(m.path)] == '/')
}

// defaultStore is the package-level store used by the MCP tools.
var defaultStore = NewSessionCookieStore()

// DefaultCookieStore returns the package-level store.
func DefaultCookieStore() *SessionCookieStore { return defaultStore }
