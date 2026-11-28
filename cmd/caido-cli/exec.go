package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/codemode"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/spf13/cobra"
)

var execCmd = &cobra.Command{
	Use:   "exec [script.js | -]",
	Short: "Run a sandboxed JavaScript script against Caido tools",
	Long: `Run a JavaScript script in the QuickJS-NG WASM sandbox with full access
to Caido tools (caido.*), encoding helpers (util.*), and scratchpad (store.*).

Examples:
  caido-cli exec -c 'return await caido.listRequests({ limit: 5 })'
  caido-cli exec sweep.js --enforce-scope
  cat sweep.js | caido-cli exec - --json
  caido-cli exec --search "replay"`,
	Args: cobra.MaximumNArgs(1),
	RunE: runExec,
}

func init() {
	execCmd.Flags().StringP("code", "c", "", "Inline JavaScript code to run")
	execCmd.Flags().String("search", "", "Search available caido.* methods and print TypeScript signatures (works offline)")
	execCmd.Flags().String("category", "", "Category filter for --search (e.g. history, replay, websocket)")
	execCmd.Flags().Bool("read-only", false, "Expose only read-only Caido tools")
	execCmd.Flags().Bool("enforce-scope", false, "Enforce Caido project scopes on outbound requests")
	execCmd.Flags().StringSlice("toolsets", nil, "Limit to these toolsets (comma separated)")
	execCmd.Flags().StringSlice("plugins", nil, "Opt in to caido_call_plugin for these manifestIds or manifestId:function entries")
	execCmd.Flags().Duration("exec-timeout", codemode.DefaultTimeout, "Hard script timeout")
	execCmd.Flags().Int("exec-max-calls", codemode.DefaultMaxCalls, "Max caido.* tool calls per script")
	execCmd.Flags().Int("exec-max-requests", codemode.DefaultMaxRequests, "Max weighted outbound HTTP/WS requests per script")
	execCmd.Flags().Int("exec-max-memory-mb", codemode.DefaultMaxMemoryMB, "Hard QuickJS heap cap in MB")
	execCmd.Flags().Int("exec-max-output-bytes", codemode.DefaultMaxOutputBytes, "Max serialized result + log bytes")
	execCmd.Flags().String("exec-audit-log", "", "Optional JSONL audit log path")
	execCmd.Flags().Bool("json", false, "Print full structured JSON output {result, logs, callsCount, httpRequestsSent, toolsUsed, durationMs, error}")
}

func runExec(cmd *cobra.Command, args []string) error {
	searchChanged := cmd.Flags().Changed("search")
	category, _ := cmd.Flags().GetString("category")
	searchQuery, _ := cmd.Flags().GetString("search")
	codeFlag, _ := cmd.Flags().GetString("code")
	jsonOut, _ := cmd.Flags().GetBool("json")

	readOnly, _ := cmd.Flags().GetBool("read-only")
	enforceScope, _ := cmd.Flags().GetBool("enforce-scope")
	toolsets, _ := cmd.Flags().GetStringSlice("toolsets")
	plugins, _ := cmd.Flags().GetStringSlice("plugins")

	timeout, _ := cmd.Flags().GetDuration("exec-timeout")
	maxCalls, _ := cmd.Flags().GetInt("exec-max-calls")
	maxRequests, _ := cmd.Flags().GetInt("exec-max-requests")
	maxMemMB, _ := cmd.Flags().GetInt("exec-max-memory-mb")
	maxOutBytes, _ := cmd.Flags().GetInt("exec-max-output-bytes")
	auditLog, _ := cmd.Flags().GetString("exec-audit-log")

	toolOpts := tools.Options{
		ReadOnly:     readOnly,
		EnforceScope: enforceScope,
		Toolsets:     toolsets,
		Plugins:      plugins,
	}
	cfg := codemode.Config{
		MaxCalls:       maxCalls,
		MaxRequests:    maxRequests,
		Timeout:        timeout,
		MaxMemoryMB:    maxMemMB,
		MaxOutputBytes: maxOutBytes,
		AuditLogPath:   auditLog,
	}

	ctx := context.Background()

	// Offline API search mode needs no live Caido URL or credentials.
	if searchChanged || (category != "" && codeFlag == "" && len(args) == 0) {
		dummyClient, err := caido.NewClient(caido.Options{URL: "http://127.0.0.1:1"})
		if err != nil {
			return fmt.Errorf("init search client: %w", err)
		}
		engine, err := codemode.NewEngine(ctx, dummyClient, toolOpts, cfg)
		if err != nil {
			return err
		}
		defer func() { _ = engine.Close() }()

		res := engine.Search(searchQuery, category, 30)
		return printSearchResult(cmd.OutOrStdout(), res, jsonOut)
	}

	script, err := resolveExecScript(codeFlag, args, cmd.InOrStdin())
	if err != nil {
		return err
	}

	client, tokenProvider, err := newClientWithProvider(cmd)
	if err != nil {
		return err
	}
	toolOpts.TokenProvider = tokenProvider

	engine, err := codemode.NewEngine(ctx, client, toolOpts, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = engine.Close() }()

	out := engine.Execute(ctx, script, int(timeout/time.Second))

	if jsonOut {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return err
		}
		if out.Error != "" {
			return fmt.Errorf("%s", out.Error)
		}
		return nil
	}

	for _, line := range out.Logs {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), line)
	}
	if out.Error != "" {
		return fmt.Errorf("%s", out.Error)
	}
	if out.Result != nil {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(out.Result); err != nil {
			return err
		}
	}
	return nil
}

func resolveExecScript(codeFlag string, args []string, stdin io.Reader) (string, error) {
	if codeFlag != "" && len(args) > 0 {
		return "", fmt.Errorf("cannot specify both -c/--code and a script file")
	}
	if codeFlag != "" {
		return codeFlag, nil
	}
	if len(args) == 0 {
		return "", fmt.Errorf("script required: pass -c <code>, a file path, '-' for stdin, or --search <query>")
	}
	if args[0] == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, 2<<20))
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
		}
		return string(b), nil
	}
	b, err := os.ReadFile(args[0])
	if err != nil {
		return "", fmt.Errorf("read script %s: %w", args[0], err)
	}
	return string(b), nil
}

func printSearchResult(w io.Writer, res codemode.SearchOutput, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	if len(res.Categories) > 0 {
		_, _ = fmt.Fprintf(w, "Caido API (%d tools):\n", res.TotalTools)
		for _, c := range res.Categories {
			_, _ = fmt.Fprintf(w, "  %-13s (%2d): %s\n", c.Category, c.Count, strings.Join(c.Methods, ", "))
		}
		if len(res.Helpers) > 0 {
			_, _ = fmt.Fprintln(w, "\nHelpers:")
			for _, h := range res.Helpers {
				_, _ = fmt.Fprintf(w, "  %s\n", h)
			}
		}
		return nil
	}
	if len(res.Tools) == 0 {
		_, _ = fmt.Fprintln(w, "No matching tools found.")
		return nil
	}
	for _, t := range res.Tools {
		ro := ""
		if t.ReadOnly {
			ro = " [read-only]"
		}
		_, _ = fmt.Fprintf(w, "// [%s]%s %s\n%s\n\n", t.Category, ro, t.Summary, t.Signature)
	}
	return nil
}
