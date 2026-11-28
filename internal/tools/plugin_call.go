package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/auth"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// pluginCallDefaultMaxBytes is how much of a function's return text is
	// handed to the model by default.
	pluginCallDefaultMaxBytes = 20000
	// pluginCallMaxBytes caps the returned text an agent can request (1 MiB).
	pluginCallMaxBytes = 1 << 20
	// pluginCallTimeout bounds one plugin function call.
	pluginCallTimeout = 2 * time.Minute
	// pluginCallResponseLimit rejects oversized REST responses before decoding
	// them into memory (4 MiB).
	pluginCallResponseLimit = 4 << 20
)

// PluginCallInput is the input for the call_plugin tool.
type PluginCallInput struct {
	Plugin string `json:"plugin" jsonschema:"required,Allowed installed plugin: manifestId (quickssrf), name (QuickSSRF), package id or backend id"`
	// Function is the name passed to sdk.api.register in the plugin backend.
	Function string `json:"function" jsonschema:"required,Function registered by the plugin backend (sdk.api.register)"`
	// Args are JSON values. Each is JSON-encoded into its own string, which
	// is what the plugin RPC route expects.
	Args []any `json:"args,omitempty" jsonschema:"Arguments, one JSON value each; each is JSON-encoded into its own string"`
	// MaxBytes caps the returned text, not the parsed result size.
	MaxBytes int `json:"maxBytes,omitempty" jsonschema:"Max bytes of the returned text (default 20000, max 1048576)"`
}

// PluginCallOutput is the result of one plugin backend function call.
type PluginCallOutput struct {
	// Plugin is the package display name.
	Plugin string `json:"plugin"`
	// ManifestID is the package manifestId, the stable plugin identifier.
	ManifestID string `json:"manifestId"`
	// BackendID is the PluginBackend id the call was sent to.
	BackendID string `json:"backendId"`
	Function  string `json:"function"`
	// Result is the plugin's returns value parsed as JSON, or the raw string
	// when it is not JSON (or was truncated).
	Result any `json:"result"`
	// Truncated reports that Result is the first MaxBytes of the text.
	Truncated bool `json:"truncated,omitempty"`
	// TotalBytes is the size of the untruncated returns text.
	TotalBytes int `json:"totalBytes"`
}

// pluginFunctionResponse is the REST envelope of the plugin function route.
type pluginFunctionResponse struct {
	Kind    string          `json:"kind"`
	Returns *string         `json:"returns"`
	Error   json.RawMessage `json:"error"`
}

// pluginFunctionError is the error object inside an envelope of kind "error".
type pluginFunctionError struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Message string `json:"message"`
}

// pluginHTTPClient reuses connections and refuses HTTP redirects so bearer
// credentials and POST RPC payloads are never redirected off the Caido route.
var pluginHTTPClient = &http.Client{
	Timeout: pluginCallTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// callPluginHandler creates the handler for caido_call_plugin, enforcing
// allowlist and resolving bearer tokens via tokenProvider (the server's shared
// refresher or static token).
func callPluginHandler(
	client *caido.Client,
	allowlist *PluginAllowlist,
	tokenProvider func(context.Context) (string, error),
) func(context.Context, *mcp.CallToolRequest, PluginCallInput) (*mcp.CallToolResult, PluginCallOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input PluginCallInput,
	) (*mcp.CallToolResult, PluginCallOutput, error) {
		function := strings.TrimSpace(input.Function)
		if function == "" {
			return nil, PluginCallOutput{}, fmt.Errorf("function is required")
		}
		if allowlist == nil {
			return nil, PluginCallOutput{}, fmt.Errorf(
				"plugin calls are disabled: configure --plugins (or CAIDO_MCP_PLUGINS)",
			)
		}

		packages, err := listPluginPackages(ctx, client)
		if err != nil {
			return nil, PluginCallOutput{}, err
		}
		target, err := resolvePluginTarget(packages, input.Plugin, allowlist)
		if err != nil {
			return nil, PluginCallOutput{}, err
		}
		if !allowlist.Allows(target.Package.ManifestID, function) {
			allowed := allowlist.AllowedFunctions(target.Package.ManifestID)
			return nil, PluginCallOutput{}, fmt.Errorf(
				"function %q on plugin %q is not in the operator's --plugins allowlist (allowed functions: %s)",
				function, target.Package.ManifestID, strings.Join(allowed, ", "),
			)
		}

		args, err := encodePluginArgs(input.Args)
		if err != nil {
			return nil, PluginCallOutput{}, err
		}
		maxBytes := input.MaxBytes
		if maxBytes <= 0 {
			maxBytes = pluginCallDefaultMaxBytes
		}
		maxBytes = min(maxBytes, pluginCallMaxBytes)

		token, err := resolvePluginBearerToken(ctx, tokenProvider)
		if err != nil {
			return nil, PluginCallOutput{}, err
		}

		returns, err := callPluginFunction(
			ctx, client.BaseURL(), target.Backend.ID, function, args, token,
		)
		if err != nil {
			return nil, PluginCallOutput{}, err
		}

		output := PluginCallOutput{
			Plugin:     target.Package.displayName(),
			ManifestID: target.Package.ManifestID,
			BackendID:  target.Backend.ID,
			Function:   function,
		}
		if returns != nil {
			text := *returns
			output.TotalBytes = len(text)
			if strings.TrimSpace(text) == "null" {
				text = ""
			}
			if len(text) > maxBytes {
				text = truncatePluginText(text, maxBytes)
				output.Truncated = true
			}
			if text != "" {
				if output.Truncated {
					// A cut JSON document is not valid JSON; hand the agent
					// the text it can still read.
					output.Result = text
				} else if json.Valid([]byte(text)) {
					var parsed any
					if err := json.Unmarshal([]byte(text), &parsed); err == nil {
						output.Result = parsed
					} else {
						output.Result = text
					}
				} else {
					output.Result = text
				}
			}
		}

		return nil, output, nil
	}
}

// resolvePluginBearerToken obtains the bearer token from the server's shared
// TokenProvider (serialized OAuth refresher or static token), falling back to
// auth.StaticToken() when no provider was injected.
func resolvePluginBearerToken(
	ctx context.Context,
	tokenProvider func(context.Context) (string, error),
) (string, error) {
	if tokenProvider != nil {
		token, err := tokenProvider(ctx)
		if err != nil {
			return "", fmt.Errorf("resolve access token: %w", err)
		}
		if token != "" {
			return token, nil
		}
	}
	if token, _ := auth.StaticToken(); token != "" {
		return token, nil
	}
	return "", fmt.Errorf(
		"no access token configured: set CAIDO_ACCESS_TOKEN or run \"caido-mcp-server login\"",
	)
}

// encodePluginArgs JSON-encodes each argument into its own string, the wire
// form the plugin RPC route expects.
func encodePluginArgs(args []any) ([]string, error) {
	encoded := make([]string, 0, len(args))
	for i, arg := range args {
		data, err := json.Marshal(arg)
		if err != nil {
			return nil, fmt.Errorf("args[%d] is not valid JSON: %w", i, err)
		}
		encoded = append(encoded, string(data))
	}
	return encoded, nil
}

// callPluginFunction posts one function call to the plugin backend route and
// returns the envelope's returns value. A nil result means the plugin returned
// JSON null.
func callPluginFunction(
	ctx context.Context,
	baseURL, backendID, function string,
	args []string,
	token string,
) (*string, error) {
	payload, err := json.Marshal(struct {
		Name string   `json:"name"`
		Args []string `json:"args"`
	}{Name: function, Args: args})
	if err != nil {
		return nil, fmt.Errorf("encode plugin call: %w", err)
	}

	endpoint := strings.TrimRight(baseURL, "/") + "/plugin/backend/" +
		url.PathEscape(backendID) + "/function"
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, endpoint, bytes.NewReader(payload),
	)
	if err != nil {
		return nil, fmt.Errorf("build plugin call: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := pluginHTTPClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf(
				"plugin call did not return within %s: the function may "+
					"still be running inside the plugin; read its state "+
					"with another function",
				pluginCallTimeout,
			)
		}
		return nil, fmt.Errorf("plugin call failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, pluginCallResponseLimit+1))
	if err != nil {
		return nil, fmt.Errorf("read plugin response: %w", err)
	}
	if len(data) > pluginCallResponseLimit {
		return nil, fmt.Errorf(
			"plugin response exceeded %d bytes; call a function that "+
				"returns less, or page it in the plugin",
			pluginCallResponseLimit,
		)
	}

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, fmt.Errorf(
			"plugin call rejected: HTTP 401 (INVALID_TOKEN); the access " +
				"token is invalid or expired, run \"caido-mcp-server login\" " +
				"or set CAIDO_ACCESS_TOKEN",
		)
	case http.StatusInternalServerError:
		return nil, pluginBackendUnavailableError(
			fmt.Sprintf("HTTP 500: %s", bodySnippet(data)),
		)
	default:
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, fmt.Errorf(
				"plugin call refused HTTP %d redirect (check Caido URL)",
				resp.StatusCode,
			)
		}
		return nil, fmt.Errorf(
			"plugin call failed: HTTP %d: %s",
			resp.StatusCode, bodySnippet(data),
		)
	}

	var envelope pluginFunctionResponse
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, fmt.Errorf(
			"plugin call returned a non-JSON body: %s", bodySnippet(data),
		)
	}

	switch envelope.Kind {
	case "success":
		if envelope.Returns != nil && *envelope.Returns == "null" {
			return nil, nil
		}
		return envelope.Returns, nil
	case "error":
		var callErr pluginFunctionError
		_ = json.Unmarshal(envelope.Error, &callErr)
		if callErr.Kind == "invalid_procedure" {
			return nil, fmt.Errorf(
				"plugin function %q is not registered; function names are "+
					"the sdk.api.register(\"...\") calls in the plugin's "+
					"backend source (see its repository)",
				function,
			)
		}
		return nil, fmt.Errorf(
			"plugin function %q failed: %s", function, bodySnippet(envelope.Error),
		)
	default:
		return nil, fmt.Errorf(
			"plugin call returned an unexpected envelope: %s",
			bodySnippet(data),
		)
	}
}

// pluginBackendUnavailableError explains the Caido 0.59 failure mode where a
// plugin backend installed while Caido is running has no live runtime.
func pluginBackendUnavailableError(detail string) error {
	return fmt.Errorf(
		"plugin backend is not available (%s): restart Caido; plugins "+
			"installed while Caido is running are not callable until then",
		detail,
	)
}

// truncatePluginText cuts s to at most max bytes without splitting a UTF-8
// rune.
func truncatePluginText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// bodySnippet trims a response body for an error message on a UTF-8 boundary.
func bodySnippet(body []byte) string {
	const limit = 300
	text := strings.TrimSpace(string(body))
	if len(text) > limit {
		text = truncatePluginText(text, limit) + "..."
	}
	if text == "" {
		return "(empty body)"
	}
	return text
}

// RegisterCallPluginToolWith registers caido_call_plugin restricted to
// allowlist and authenticated via tokenProvider. This tool is opt-in only and
// must never be registered without an explicit operator allowlist.
func RegisterCallPluginToolWith(
	server *mcp.Server,
	client *caido.Client,
	allowlist *PluginAllowlist,
	tokenProvider func(context.Context) (string, error),
) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "caido_call_plugin",
		Title: "Call Plugin Function",
		Description: fmt.Sprintf(
			`Call an allowlisted Caido plugin backend function (sdk.api.register). `+
				`Allowed by operator: %s. plugin matches an allowed package manifestId, `+
				`name, package id or backend id, case-insensitively; function is the `+
				`registered name; args are JSON values, each sent as its own JSON string. `+
				`caido_list_plugins shows installed plugins and backend state. `+
				`Output is capped at maxBytes (default 20000, max 1048576) and is not redacted.`,
			allowlist.Summary(),
		),
		Annotations: writeAnn(true, false, true),
	}, callPluginHandler(client, allowlist, tokenProvider))
}
