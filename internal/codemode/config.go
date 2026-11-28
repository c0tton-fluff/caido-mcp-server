package codemode

import (
	"fmt"
	"time"
)

const (
	// DefaultMaxCalls bounds total caido.* tool + resource calls per script.
	DefaultMaxCalls = 50
	// DefaultMaxRequests bounds weighted outbound HTTP/WS requests per script.
	DefaultMaxRequests = 100
	// DefaultTimeout bounds wall-clock execution of one script.
	DefaultTimeout = 30 * time.Second
	// DefaultMaxMemoryMB bounds the QuickJS heap inside WebAssembly.
	DefaultMaxMemoryMB = 64
	// DefaultMaxOutputBytes bounds serialized JSON result + console logs.
	DefaultMaxOutputBytes = 32768
	// maxStoreBytes caps the per-server in-memory scratchpad (store.*).
	maxStoreBytes = 2 << 20
	// maxLogEntries bounds individual console.log entries captured per script.
	maxLogEntries = 500
)

// Config holds operator-only guardrails for sandboxed JavaScript execution.
// Callers (including the LLM) can never raise any cap above these ceilings.
type Config struct {
	MaxCalls       int
	MaxRequests    int
	Timeout        time.Duration
	MaxMemoryMB    int
	MaxOutputBytes int
	AuditLogPath   string
}

// DefaultConfig returns the default operator guardrails.
func DefaultConfig() Config {
	return Config{
		MaxCalls:       DefaultMaxCalls,
		MaxRequests:    DefaultMaxRequests,
		Timeout:        DefaultTimeout,
		MaxMemoryMB:    DefaultMaxMemoryMB,
		MaxOutputBytes: DefaultMaxOutputBytes,
	}
}

// Normalize fills zero/negative numeric fields with defaults and validates
// explicit values.
func (c Config) Normalize() Config {
	if c.MaxCalls <= 0 {
		c.MaxCalls = DefaultMaxCalls
	}
	if c.MaxRequests <= 0 {
		c.MaxRequests = DefaultMaxRequests
	}
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	if c.MaxMemoryMB <= 0 {
		c.MaxMemoryMB = DefaultMaxMemoryMB
	}
	if c.MaxOutputBytes <= 0 {
		c.MaxOutputBytes = DefaultMaxOutputBytes
	}
	return c
}

// Validate checks explicit operator config values for sanity.
func (c Config) Validate() error {
	if c.MaxCalls < 0 {
		return fmt.Errorf("exec-max-calls must be >= 0, got %d", c.MaxCalls)
	}
	if c.MaxRequests < 0 {
		return fmt.Errorf("exec-max-requests must be >= 0, got %d", c.MaxRequests)
	}
	if c.Timeout < 0 {
		return fmt.Errorf("exec-timeout must be >= 0, got %s", c.Timeout)
	}
	if c.MaxMemoryMB < 0 {
		return fmt.Errorf("exec-max-memory-mb must be >= 0, got %d", c.MaxMemoryMB)
	}
	if c.MaxOutputBytes < 0 {
		return fmt.Errorf("exec-max-output-bytes must be >= 0, got %d", c.MaxOutputBytes)
	}
	return nil
}

// outboundRequestWeight returns how many outbound HTTP/WS target requests a
// tool call represents for --exec-max-requests budgeting.
func outboundRequestWeight(mcpToolName string, args map[string]any) int {
	switch mcpToolName {
	case "caido_send_request", "caido_edit_request", "caido_ws_connect", "caido_ws_send":
		return 1
	case "caido_batch_send", "caido_race_pipeline", "caido_race_window_send":
		if rawReqs, ok := args["requests"]; ok {
			if list, ok := rawReqs.([]any); ok && len(list) > 0 {
				return len(list)
			}
		}
		return 1
	default:
		return 0
	}
}
