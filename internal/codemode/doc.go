// Package codemode implements an opt-in, sandboxed JavaScript execution layer
// over the Caido MCP toolset (caido-cli exec and caido-mcp-server --code-mode).
//
// Scripts execute inside an isolated QuickJS-NG WebAssembly runtime (Wazero,
// zero CGO) with operator-controlled call, outbound-request, memory, timeout,
// and output limits, and talk to the existing MCP tools through an in-memory
// MCP transport registered with the exact same tools.Options (--enforce-scope,
// --read-only, --toolsets, --plugins).
package codemode
