package codemode

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// ScratchStore is a thread-safe, bounded per-engine in-memory key/value store
// exposed to scripts as `store.*`. Total serialized JSON bytes are capped at
// maxBytes (default 2 MiB) so scripts cannot accumulate unbounded Go memory
// across calls.
type ScratchStore struct {
	mu       sync.Mutex
	maxBytes int
	total    int
	data     map[string][]byte
}

// NewScratchStore creates a bounded scratchpad store.
func NewScratchStore(maxBytes int) *ScratchStore {
	if maxBytes <= 0 {
		maxBytes = maxStoreBytes
	}
	return &ScratchStore{
		maxBytes: maxBytes,
		data:     make(map[string][]byte),
	}
}

// Get returns the raw JSON bytes stored for key, or nil if absent.
func (s *ScratchStore) Get(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	if !ok {
		return nil, false
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, true
}

// Set stores a JSON-encoded value under key, enforcing the total byte cap.
func (s *ScratchStore) Set(key string, rawJSON []byte) error {
	if key == "" {
		return fmt.Errorf("store.set: key must not be empty")
	}
	if !json.Valid(rawJSON) {
		return fmt.Errorf("store.set: value must be valid JSON")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	prev := len(s.data[key])
	if _, existed := s.data[key]; existed {
		prev += len(key)
	}
	next := len(key) + len(rawJSON)
	if s.total-prev+next > s.maxBytes {
		return fmt.Errorf(
			"store.set: scratchpad limit (%d bytes) exceeded; delete unused keys or call store.clear()",
			s.maxBytes,
		)
	}
	cp := make([]byte, len(rawJSON))
	copy(cp, rawJSON)
	s.data[key] = cp
	s.total = s.total - prev + next
	return nil
}

// Delete removes key and returns whether it existed.
func (s *ScratchStore) Delete(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	if !ok {
		return false
	}
	delete(s.data, key)
	s.total -= len(key) + len(v)
	return true
}

// Keys returns all stored keys in sorted order.
func (s *ScratchStore) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.data))
}

// Clear removes every entry from the store.
func (s *ScratchStore) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.data)
	s.total = 0
}

// evalUtil implements the pure-Go `util.*` sandbox helpers, returning JSON
// encoded strings so the JS wrapper can return strings or structured objects.
func evalUtil(op, arg string) (string, error) {
	switch op {
	case "base64Encode":
		return jsonString(base64.StdEncoding.EncodeToString([]byte(arg))), nil
	case "base64Decode":
		b, err := decodeLenientBase64(arg)
		if err != nil {
			return "", fmt.Errorf("util.base64Decode: %w", err)
		}
		return jsonString(string(b)), nil
	case "urlEncode":
		return jsonString(url.QueryEscape(arg)), nil
	case "urlDecode":
		s, err := url.QueryUnescape(arg)
		if err != nil {
			return "", fmt.Errorf("util.urlDecode: %w", err)
		}
		return jsonString(s), nil
	case "hexEncode":
		return jsonString(hex.EncodeToString([]byte(arg))), nil
	case "hexDecode":
		b, err := hex.DecodeString(strings.TrimSpace(arg))
		if err != nil {
			return "", fmt.Errorf("util.hexDecode: %w", err)
		}
		return jsonString(string(b)), nil
	case "sha256":
		sum := sha256.Sum256([]byte(arg))
		return jsonString(hex.EncodeToString(sum[:])), nil
	case "jwtDecode":
		decoded, err := decodeJWT(arg)
		if err != nil {
			return "", fmt.Errorf("util.jwtDecode: %w", err)
		}
		b, err := json.Marshal(decoded)
		if err != nil {
			return "", err
		}
		return string(b), nil
	default:
		return "", fmt.Errorf("unknown util helper %q", op)
	}
}

// decodeLenientBase64 accepts standard or URL-safe base64, with or without padding.
func decodeLenientBase64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

type decodedJWT struct {
	Header    any    `json:"header"`
	Payload   any    `json:"payload"`
	Signature string `json:"signature"`
}

func decodeJWT(token string) (*decodedJWT, error) {
	token = strings.TrimSpace(token)
	token = strings.TrimPrefix(token, "Bearer ")
	token = strings.TrimPrefix(token, "bearer ")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("expected 3 dot-separated JWT segments, got %d", len(parts))
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("decode header: %w", err)
	}
	payBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}
	var hdr any
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		hdr = string(hdrBytes)
	}
	var pay any
	if err := json.Unmarshal(payBytes, &pay); err != nil {
		pay = string(payBytes)
	}
	return &decodedJWT{
		Header:    hdr,
		Payload:   pay,
		Signature: parts[2],
	}, nil
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
