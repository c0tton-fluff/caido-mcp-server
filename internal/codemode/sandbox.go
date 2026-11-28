package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/fastschema/qjs"
)

// ToolBinding maps one registered inner MCP tool to its JS method aliases.
type ToolBinding struct {
	MCPName   string `json:"mcp"`
	CamelName string `json:"camel"`
	SnakeName string `json:"snake"`
}

// HostBridge exposes the bounded Go host operations to a sandbox execution.
type HostBridge struct {
	ToolBindings []ToolBinding
	CallTool     func(mcpName, argsJSON string) (string, error)
	ReadResource func(uri string) (string, error)
	Util         func(op, arg string) (string, error)
	Store        func(op, key, valJSON string) (string, error)
	Log          func(level, msg string)
}

// Sandbox abstracts the JS execution runtime so Engine is decoupled from a
// specific JS engine implementation.
type Sandbox interface {
	Run(ctx context.Context, code string, maxMemoryMB int, timeout time.Duration, bridge HostBridge) (resultJSON string, err error)
	Close() error
}

// qjsSandbox runs each script in a fresh QuickJS-NG WebAssembly runtime
// (Wazero, zero CGO) backed by an empty read-only WASI directory.
type qjsSandbox struct {
	emptyDir string
}

func newQJSSandbox() (*qjsSandbox, error) {
	dir, err := os.MkdirTemp("", "caido-codemode-sandbox-*")
	if err != nil {
		return nil, fmt.Errorf("create sandbox empty dir: %w", err)
	}
	// Read-only empty directory so WASI has zero writable or readable host paths.
	if err := os.Chmod(dir, 0o500); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("chmod sandbox empty dir: %w", err)
	}
	return &qjsSandbox{emptyDir: dir}, nil
}

func (s *qjsSandbox) Close() error {
	if s == nil || s.emptyDir == "" {
		return nil
	}
	_ = os.Chmod(s.emptyDir, 0o700)
	return os.RemoveAll(s.emptyDir)
}

func (s *qjsSandbox) Run(
	ctx context.Context,
	code string,
	maxMemoryMB int,
	timeout time.Duration,
	bridge HostBridge,
) (resultJSON string, err error) {
	if maxMemoryMB <= 0 {
		maxMemoryMB = DefaultMaxMemoryMB
	}

	rt, err := qjs.New(qjs.Option{
		Context:            ctx,
		CloseOnContextDone: true,
		CWD:                s.emptyDir,
		MemoryLimit:        maxMemoryMB << 20,
		MaxStackSize:       1 << 20,
		Stdout:             io.Discard,
		Stderr:             io.Discard,
	})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("script timed out after %s", timeout)
		}
		return "", fmt.Errorf("init sandbox runtime: %w", err)
	}
	defer func() {
		// Closing a Wazero module that already aborted on context cancellation
		// can panic inside qjs; recover so the Go server stays healthy.
		defer func() { _ = recover() }()
		rt.Close()
	}()

	// Catch panics raised by qjs when Wazero aborts a running WASM call due to
	// context deadline/cancellation.
	defer func() {
		if r := recover(); r != nil {
			switch {
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				resultJSON = ""
				err = fmt.Errorf("script timed out after %s", timeout)
			case errors.Is(ctx.Err(), context.Canceled):
				resultJSON = ""
				err = fmt.Errorf("script canceled")
			default:
				resultJSON = ""
				err = fmt.Errorf("sandbox execution aborted: %v", r)
			}
		}
	}()

	jsCtx := rt.Context()

	// Bind the 5 compact Go host bridge functions.
	jsCtx.SetFunc("__caidoCall", func(this *qjs.This) (*qjs.Value, error) {
		args := this.Args()
		if len(args) < 1 {
			return nil, fmt.Errorf("tool name is required")
		}
		mcpName := args[0].String()
		argsJSON := "{}"
		if len(args) >= 2 && !args[1].IsUndefined() && !args[1].IsNull() {
			argsJSON = args[1].String()
		}
		out, callErr := bridge.CallTool(mcpName, argsJSON)
		if callErr != nil {
			return nil, callErr
		}
		return this.Context().NewString(out), nil
	})

	jsCtx.SetFunc("__caidoReadResource", func(this *qjs.This) (*qjs.Value, error) {
		args := this.Args()
		if len(args) < 1 {
			return nil, fmt.Errorf("resource uri is required")
		}
		out, readErr := bridge.ReadResource(args[0].String())
		if readErr != nil {
			return nil, readErr
		}
		return this.Context().NewString(out), nil
	})

	jsCtx.SetFunc("__utilCall", func(this *qjs.This) (*qjs.Value, error) {
		args := this.Args()
		if len(args) < 2 {
			return nil, fmt.Errorf("util helper requires op and input string")
		}
		out, utilErr := bridge.Util(args[0].String(), args[1].String())
		if utilErr != nil {
			return nil, utilErr
		}
		return this.Context().NewString(out), nil
	})

	jsCtx.SetFunc("__storeCall", func(this *qjs.This) (*qjs.Value, error) {
		args := this.Args()
		if len(args) < 1 {
			return nil, fmt.Errorf("store op is required")
		}
		op := args[0].String()
		key := ""
		if len(args) >= 2 && !args[1].IsUndefined() && !args[1].IsNull() {
			key = args[1].String()
		}
		valJSON := "null"
		if len(args) >= 3 && !args[2].IsUndefined() {
			valJSON = args[2].String()
		}
		out, storeErr := bridge.Store(op, key, valJSON)
		if storeErr != nil {
			return nil, storeErr
		}
		return this.Context().NewString(out), nil
	})

	jsCtx.SetFunc("__log", func(this *qjs.This) (*qjs.Value, error) {
		args := this.Args()
		if len(args) >= 2 {
			bridge.Log(args[0].String(), args[1].String())
		}
		return this.Context().NewUndefined(), nil
	})

	// Build and run the sandbox bootstrap defining caido, util, store, console.
	bindingsJSON, err := json.Marshal(bridge.ToolBindings)
	if err != nil {
		return "", fmt.Errorf("encode tool bindings: %w", err)
	}
	bootstrap := buildBootstrapJS(string(bindingsJSON))
	bootVal, err := jsCtx.Eval("bootstrap.js", qjs.Code(bootstrap))
	if err != nil {
		return "", fmt.Errorf("sandbox bootstrap failed: %w", err)
	}
	bootVal.Free()

	// Wrap user script inside an async IIFE and serialize its return value.
	wrapped := "(async () => {\n" +
		"  const __res = await (async () => {\n" +
		code + "\n" +
		"  })();\n" +
		"  return __safeStringify(__res === undefined ? null : __res);\n" +
		"})()"

	val, err := jsCtx.Eval("script.js", qjs.Code(wrapped))
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("script timed out after %s", timeout)
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", fmt.Errorf("script canceled")
		}
		return "", cleanJSError(err)
	}
	if val.IsPromise() {
		awaited, awaitErr := val.Await()
		val.Free()
		if awaitErr != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", fmt.Errorf("script timed out after %s", timeout)
			}
			return "", cleanJSError(awaitErr)
		}
		val = awaited
	}
	defer val.Free()

	return val.String(), nil
}

func buildBootstrapJS(bindingsJSON string) string {
	return `(() => {
  const __call = globalThis.__caidoCall;
  const __readRes = globalThis.__caidoReadResource;
  const __util = globalThis.__utilCall;
  const __store = globalThis.__storeCall;
  const __logFn = globalThis.__log;
  delete globalThis.__caidoCall;
  delete globalThis.__caidoReadResource;
  delete globalThis.__utilCall;
  delete globalThis.__storeCall;
  delete globalThis.__log;

  const __safeStringify = (value) => {
    const seen = new WeakSet();
    return JSON.stringify(value, (k, v) => {
      if (typeof v === "bigint") return v.toString();
      if (typeof v === "object" && v !== null) {
        if (seen.has(v)) return "[Circular]";
        seen.add(v);
      }
      return v;
    });
  };
  globalThis.__safeStringify = __safeStringify;

  const __formatLogArg = (a) => {
    if (typeof a === "string") return a;
    if (a instanceof Error) return a.stack || a.message || String(a);
    try { return __safeStringify(a); } catch (_) { return String(a); }
  };

  globalThis.console = Object.freeze({
    log: (...args) => __logFn("log", args.map(__formatLogArg).join(" ")),
    warn: (...args) => __logFn("warn", args.map(__formatLogArg).join(" ")),
    error: (...args) => __logFn("error", args.map(__formatLogArg).join(" ")),
    info: (...args) => __logFn("log", args.map(__formatLogArg).join(" ")),
  });

  const caidoObj = {
    readResource: async (uri) => {
      const raw = __readRes(String(uri));
      try { return JSON.parse(raw); } catch (_) { return raw; }
    },
  };

  const bindings = ` + bindingsJSON + `;
  for (const b of bindings) {
    const fn = async (args) => {
      const payload = args === undefined ? "{}" : JSON.stringify(args);
      const raw = __call(b.mcp, payload);
      return JSON.parse(raw);
    };
    caidoObj[b.camel] = fn;
    if (b.snake && b.snake !== b.camel) {
      caidoObj[b.snake] = fn;
    }
  }
  globalThis.caido = Object.freeze(caidoObj);

  const callUtil = (op) => (s) => JSON.parse(__util(op, String(s ?? "")));
  globalThis.util = Object.freeze({
    base64Encode: callUtil("base64Encode"),
    base64Decode: callUtil("base64Decode"),
    urlEncode: callUtil("urlEncode"),
    urlDecode: callUtil("urlDecode"),
    hexEncode: callUtil("hexEncode"),
    hexDecode: callUtil("hexDecode"),
    sha256: callUtil("sha256"),
    jwtDecode: callUtil("jwtDecode"),
  });

  globalThis.store = Object.freeze({
    get: (k) => JSON.parse(__store("get", String(k), "null")),
    set: (k, v) => { __store("set", String(k), __safeStringify(v === undefined ? null : v)); },
    delete: (k) => JSON.parse(__store("delete", String(k), "null")),
    keys: () => JSON.parse(__store("keys", "", "null")),
    clear: () => { __store("clear", "", "null"); },
  });
})();`
}

func cleanJSError(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(err.Error())
	return errors.New(msg)
}
