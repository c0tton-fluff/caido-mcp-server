package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/spf13/cobra"
)

func execTestRoot(t *testing.T) *cobra.Command {
	t.Helper()
	root := &cobra.Command{Use: "caido-cli"}
	root.PersistentFlags().StringP("url", "u", "", "")
	root.AddCommand(execCmd)
	t.Cleanup(func() {
		root.RemoveCommand(execCmd)
	})
	return root
}

func TestResolveExecScript(t *testing.T) {
	t.Run("inline -c", func(t *testing.T) {
		got, err := resolveExecScript("return 1;", nil, strings.NewReader(""))
		if err != nil || got != "return 1;" {
			t.Fatalf("got (%q, %v)", got, err)
		}
	})

	t.Run("stdin -", func(t *testing.T) {
		got, err := resolveExecScript("", []string{"-"}, strings.NewReader("return 2;"))
		if err != nil || got != "return 2;" {
			t.Fatalf("got (%q, %v)", got, err)
		}
	})

	t.Run("script file", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "s.js")
		if err := os.WriteFile(p, []byte("return 3;"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := resolveExecScript("", []string{p}, strings.NewReader(""))
		if err != nil || got != "return 3;" {
			t.Fatalf("got (%q, %v)", got, err)
		}
	})

	t.Run("rejects both -c and file", func(t *testing.T) {
		if _, err := resolveExecScript("return 1;", []string{"foo.js"}, strings.NewReader("")); err == nil {
			t.Fatal("expected error when both -c and file are given")
		}
	})

	t.Run("rejects missing script", func(t *testing.T) {
		if _, err := resolveExecScript("", nil, strings.NewReader("")); err == nil {
			t.Fatal("expected error when no script is provided")
		}
	})
}

func TestExecSearchOffline(t *testing.T) {
	t.Setenv("CAIDO_URL", "")
	t.Setenv("CAIDO_ACCESS_TOKEN", "")
	t.Setenv("CAIDO_PAT", "")

	var out bytes.Buffer
	root := execTestRoot(t)
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"exec", "--search", "listRequests"})
	t.Cleanup(func() {
		_ = execCmd.Flags().Set("search", "")
		execCmd.Flags().Lookup("search").Changed = false
	})

	if err := root.Execute(); err != nil {
		t.Fatalf("exec --search failed: %v", err)
	}
	if !strings.Contains(out.String(), "caido.listRequests(") {
		t.Fatalf("expected signature in output, got:\n%s", out.String())
	}
}

func TestExecInlineAgainstMockCaido(t *testing.T) {
	mock := testutil.NewMockHandler()
	mock.On("ListScopes", map[string]any{
		"scopes": []map[string]any{
			{"id": "s1", "name": "corp", "allowlist": []string{"*.corp.local"}, "denylist": []string{}},
		},
	})
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)

	t.Setenv("CAIDO_URL", srv.URL)
	t.Setenv("CAIDO_ACCESS_TOKEN", "dummy-token")
	t.Setenv("CAIDO_PAT", "")

	var stdout, stderr bytes.Buffer
	root := execTestRoot(t)
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"exec", "--json", "-c", `const r = await caido.listScopes(); return r.scopes[0].name;`})
	t.Cleanup(func() {
		_ = execCmd.Flags().Set("code", "")
		_ = execCmd.Flags().Set("json", "false")
	})

	if err := root.Execute(); err != nil {
		t.Fatalf("exec -c failed: %v (stderr: %s)", err, stderr.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json output: %v (%s)", err, stdout.String())
	}
	if parsed["result"] != "corp" || parsed["callsCount"] != float64(1) {
		t.Fatalf("unexpected exec output: %#v", parsed)
	}
}
