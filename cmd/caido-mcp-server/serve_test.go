package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/auth"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/codemode"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/spf13/cobra"
)

func newTestServeCmd() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().Bool("read-only", false, "")
	cmd.Flags().Bool("enforce-scope", false, "")
	cmd.Flags().StringSlice("toolsets", nil, "")
	cmd.Flags().Bool("compact", false, "")
	cmd.Flags().StringSlice("plugins", nil, "")
	cmd.Flags().Bool("code-mode", false, "")
	cmd.Flags().Int("exec-max-calls", 0, "")
	cmd.Flags().Int("exec-max-requests", 0, "")
	cmd.Flags().Duration("exec-timeout", 0, "")
	cmd.Flags().Int("exec-max-memory-mb", 0, "")
	cmd.Flags().Int("exec-max-output-bytes", 0, "")
	cmd.Flags().String("exec-audit-log", "", "")
	return cmd
}

func TestServeOptions(t *testing.T) {
	tests := []struct {
		name    string
		flags   map[string]string
		env     map[string]string
		want    tools.Options
		wantErr string
	}{
		{
			name: "defaults",
			want: tools.Options{},
		},
		{
			name: "all flags",
			flags: map[string]string{
				"read-only":     "true",
				"enforce-scope": "true",
				"compact":       "true",
				"toolsets":      "traffic,replay",
				"plugins":       "quickssrf:createSession,quickssrf:getInteractions",
			},
			want: tools.Options{
				ReadOnly:     true,
				EnforceScope: true,
				Compact:      true,
				Toolsets:     []string{"traffic", "replay"},
				Plugins:      []string{"quickssrf:createSession", "quickssrf:getInteractions"},
			},
		},
		{
			name: "all env vars",
			env: map[string]string{
				"CAIDO_MCP_READ_ONLY":     "1",
				"CAIDO_MCP_ENFORCE_SCOPE": "true",
				"CAIDO_MCP_COMPACT":       "1",
				"CAIDO_MCP_TOOLSETS":      "traffic,scopes",
				"CAIDO_MCP_PLUGINS":       "quickssrf,403bypasser:getScans",
			},
			want: tools.Options{
				ReadOnly:     true,
				EnforceScope: true,
				Compact:      true,
				Toolsets:     []string{"traffic", "scopes"},
				Plugins:      []string{"quickssrf", "403bypasser:getScans"},
			},
		},
		{
			name: "toolsets flag overrides env",
			flags: map[string]string{
				"toolsets": "findings",
			},
			env: map[string]string{
				"CAIDO_MCP_TOOLSETS": "traffic,replay",
			},
			want: tools.Options{
				Toolsets: []string{"findings"},
			},
		},
		{
			name: "invalid read-only env",
			env: map[string]string{
				"CAIDO_MCP_READ_ONLY": "nope",
			},
			wantErr: "CAIDO_MCP_READ_ONLY",
		},
		{
			name: "invalid enforce-scope env",
			env: map[string]string{
				"CAIDO_MCP_ENFORCE_SCOPE": "maybe",
			},
			wantErr: "CAIDO_MCP_ENFORCE_SCOPE",
		},
		{
			name: "invalid compact env",
			env: map[string]string{
				"CAIDO_MCP_COMPACT": "on",
			},
			wantErr: "CAIDO_MCP_COMPACT",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range []string{
				"CAIDO_MCP_READ_ONLY",
				"CAIDO_MCP_ENFORCE_SCOPE",
				"CAIDO_MCP_COMPACT",
				"CAIDO_MCP_TOOLSETS",
				"CAIDO_MCP_PLUGINS",
			} {
				t.Setenv(k, tc.env[k])
			}

			cmd := newTestServeCmd()
			for flag, val := range tc.flags {
				if err := cmd.Flags().Set(flag, val); err != nil {
					t.Fatalf("set flag %s=%s: %v", flag, val, err)
				}
			}

			got, err := serveOptions(cmd)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("serveOptions = %+v, want error containing %q", got, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("err = %q, want substring %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("serveOptions unexpected error: %v", err)
			}
			if got.ReadOnly != tc.want.ReadOnly ||
				got.EnforceScope != tc.want.EnforceScope ||
				got.Compact != tc.want.Compact ||
				!slices.Equal(got.Toolsets, tc.want.Toolsets) ||
				!slices.Equal(got.Plugins, tc.want.Plugins) {
				t.Fatalf("serveOptions = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestBoolOption_ErrorMentionsEnvVar(t *testing.T) {
	t.Setenv("CAIDO_MCP_READ_ONLY", "invalid")
	cmd := newTestServeCmd()

	got, err := boolOption(cmd, "read-only", "CAIDO_MCP_READ_ONLY")
	if err == nil {
		t.Fatalf("boolOption = (%v, nil), want error", got)
	}
	if !strings.Contains(err.Error(), "CAIDO_MCP_READ_ONLY") {
		t.Errorf("err = %q, want env var name in error", err.Error())
	}
}

func TestCodeModeOptions(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		for _, k := range []string{
			"CAIDO_MCP_CODE_MODE", "CAIDO_MCP_EXEC_MAX_CALLS",
			"CAIDO_MCP_EXEC_MAX_REQUESTS", "CAIDO_MCP_EXEC_TIMEOUT",
			"CAIDO_MCP_EXEC_MAX_MEMORY_MB", "CAIDO_MCP_EXEC_MAX_OUTPUT_BYTES",
			"CAIDO_MCP_EXEC_AUDIT_LOG",
		} {
			t.Setenv(k, "")
		}
		on, cfg, err := codeModeOptions(newTestServeCmd())
		if err != nil {
			t.Fatal(err)
		}
		if on || cfg != codemode.DefaultConfig() {
			t.Fatalf("got (%v, %+v), want (false, %+v)", on, cfg, codemode.DefaultConfig())
		}
	})

	t.Run("env vars", func(t *testing.T) {
		t.Setenv("CAIDO_MCP_CODE_MODE", "1")
		t.Setenv("CAIDO_MCP_EXEC_MAX_CALLS", "25")
		t.Setenv("CAIDO_MCP_EXEC_MAX_REQUESTS", "40")
		t.Setenv("CAIDO_MCP_EXEC_TIMEOUT", "15s")
		t.Setenv("CAIDO_MCP_EXEC_MAX_MEMORY_MB", "32")
		t.Setenv("CAIDO_MCP_EXEC_MAX_OUTPUT_BYTES", "16384")
		t.Setenv("CAIDO_MCP_EXEC_AUDIT_LOG", "/tmp/audit.jsonl")

		on, cfg, err := codeModeOptions(newTestServeCmd())
		if err != nil {
			t.Fatal(err)
		}
		if !on || cfg.MaxCalls != 25 || cfg.MaxRequests != 40 ||
			cfg.Timeout != 15*time.Second || cfg.MaxMemoryMB != 32 ||
			cfg.MaxOutputBytes != 16384 || cfg.AuditLogPath != "/tmp/audit.jsonl" {
			t.Fatalf("unexpected config: on=%v cfg=%+v", on, cfg)
		}
	})

	t.Run("invalid boolean fails closed", func(t *testing.T) {
		t.Setenv("CAIDO_MCP_CODE_MODE", "maybe")
		if _, _, err := codeModeOptions(newTestServeCmd()); err == nil {
			t.Fatal("expected error for invalid CAIDO_MCP_CODE_MODE")
		}
	})
}

func TestStaticTokenIntegration(t *testing.T) {
	t.Run("neither set", func(t *testing.T) {
		t.Setenv("CAIDO_ACCESS_TOKEN", "")
		t.Setenv("CAIDO_PAT", "")
		tok, src := auth.StaticToken()
		if tok != "" || src != "" {
			t.Fatalf("StaticToken() = (%q, %q), want empty", tok, src)
		}
	})

	t.Run("CAIDO_ACCESS_TOKEN preferred over CAIDO_PAT", func(t *testing.T) {
		t.Setenv("CAIDO_ACCESS_TOKEN", "preferred-token")
		t.Setenv("CAIDO_PAT", "legacy-pat")
		tok, src := auth.StaticToken()
		if tok != "preferred-token" || src != "CAIDO_ACCESS_TOKEN" {
			t.Fatalf("StaticToken() = (%q, %q), want (preferred-token, CAIDO_ACCESS_TOKEN)", tok, src)
		}
	})

	t.Run("CAIDO_PAT fallback", func(t *testing.T) {
		t.Setenv("CAIDO_ACCESS_TOKEN", "")
		t.Setenv("CAIDO_PAT", "legacy-pat")
		tok, src := auth.StaticToken()
		if tok != "legacy-pat" || src != "CAIDO_PAT" {
			t.Fatalf("StaticToken() = (%q, %q), want (legacy-pat, CAIDO_PAT)", tok, src)
		}
	})
}

func TestGetTokenAndStore(t *testing.T) {
	const caidoURL = "http://127.0.0.1:8080"

	t.Run("no stored token", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		client, err := caido.NewClient(caido.Options{URL: caidoURL})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, _, err = getTokenAndStore(context.Background(), client, caidoURL)
		if err == nil {
			t.Fatal("expected error when no token is stored")
		}
		if !strings.Contains(err.Error(), "no authentication token found") {
			t.Errorf("err = %q, want mention of missing token", err.Error())
		}
		if !strings.Contains(err.Error(), "caido-mcp-server login") {
			t.Errorf("err = %q, want login guidance", err.Error())
		}
	})

	t.Run("valid stored token", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		store, err := auth.NewTokenStore(caidoURL)
		if err != nil {
			t.Fatalf("NewTokenStore: %v", err)
		}
		if err := store.Save(&auth.StoredToken{
			AccessToken:  "valid-access",
			RefreshToken: "valid-refresh",
			ExpiresAt:    time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatalf("Save: %v", err)
		}

		client, err := caido.NewClient(caido.Options{URL: caidoURL})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		tok, gotStore, err := getTokenAndStore(context.Background(), client, caidoURL)
		if err != nil {
			t.Fatalf("getTokenAndStore: %v", err)
		}
		if tok != "valid-access" {
			t.Errorf("token = %q, want %q", tok, "valid-access")
		}
		if gotStore == nil {
			t.Fatal("returned tokenStore is nil")
		}
	})

	t.Run("expired token without refresh token", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		store, err := auth.NewTokenStore(caidoURL)
		if err != nil {
			t.Fatalf("NewTokenStore: %v", err)
		}
		if err := store.Save(&auth.StoredToken{
			AccessToken: "expired-access",
			ExpiresAt:   time.Now().Add(-time.Hour),
		}); err != nil {
			t.Fatalf("Save: %v", err)
		}

		client, err := caido.NewClient(caido.Options{URL: caidoURL})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, _, err = getTokenAndStore(context.Background(), client, caidoURL)
		if err == nil {
			t.Fatal("expected error for expired token without refresh token")
		}
		if !strings.Contains(err.Error(), "no refresh token") {
			t.Errorf("err = %q, want mention of no refresh token", err.Error())
		}
	})

	t.Run("invalid server URL", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		client, err := caido.NewClient(caido.Options{URL: caidoURL})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, _, err = getTokenAndStore(context.Background(), client, "")
		if err == nil {
			t.Fatal("expected error for empty URL")
		}
		if !strings.Contains(err.Error(), "failed to create token store") {
			t.Errorf("err = %q, want token store creation error", err.Error())
		}
	})

	t.Run("corrupt token file", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		store, err := auth.NewTokenStore(caidoURL)
		if err != nil {
			t.Fatalf("NewTokenStore: %v", err)
		}
		// Seed a file via Save so we know the exact token file in ~/.caido-mcp/tokens/.
		if err := store.Save(&auth.StoredToken{AccessToken: "seed"}); err != nil {
			t.Fatalf("Save: %v", err)
		}
		tokensDir := filepath.Join(home, ".caido-mcp", "tokens")
		entries, err := os.ReadDir(tokensDir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("ReadDir(%q): entries=%v err=%v", tokensDir, entries, err)
		}
		tokenFile := filepath.Join(tokensDir, entries[0].Name())
		if err := os.WriteFile(tokenFile, []byte("{corrupt"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		client, err := caido.NewClient(caido.Options{URL: caidoURL})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		_, _, err = getTokenAndStore(context.Background(), client, caidoURL)
		if err == nil {
			t.Fatal("expected error for corrupt token file")
		}
		if !strings.Contains(err.Error(), "failed to load token") {
			t.Errorf("err = %q, want failed to load token error", err.Error())
		}
	})
}

func TestGetTokenAndStore_RefreshesExpiredToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	expiresAt := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			OperationName string `json:"operationName"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		if req.OperationName != "RefreshAuthenticationToken" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"errors": []map[string]string{{"message": "unexpected op: " + req.OperationName}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"refreshAuthenticationToken": map[string]any{
					"token": map[string]any{
						"accessToken":  "refreshed-access",
						"refreshToken": "refreshed-refresh",
						"expiresAt":    expiresAt,
						"scopes":       []string{},
					},
					"error": nil,
				},
			},
		})
	}))
	t.Cleanup(srv.Close)

	store, err := auth.NewTokenStore(srv.URL)
	if err != nil {
		t.Fatalf("NewTokenStore: %v", err)
	}
	if err := store.Save(&auth.StoredToken{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	client, err := caido.NewClient(caido.Options{URL: srv.URL})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	tok, gotStore, err := getTokenAndStore(context.Background(), client, srv.URL)
	if err != nil {
		t.Fatalf("getTokenAndStore: %v", err)
	}
	if tok != "refreshed-access" {
		t.Errorf("token = %q, want %q", tok, "refreshed-access")
	}
	if gotStore == nil {
		t.Fatal("returned tokenStore is nil")
	}

	loaded, err := gotStore.Load()
	if err != nil || loaded == nil {
		t.Fatalf("Load after refresh: token=%v err=%v", loaded, err)
	}
	if loaded.AccessToken != "refreshed-access" || loaded.RefreshToken != "refreshed-refresh" {
		t.Errorf("persisted token = %+v, want refreshed tokens", loaded)
	}
}
