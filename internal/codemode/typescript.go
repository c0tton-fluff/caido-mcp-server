package codemode

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolDoc describes one registered inner MCP tool in compact TypeScript form
// for caido_search, error hints, and Code Mode instructions.
type ToolDoc struct {
	MCPName     string `json:"mcpName"`
	CamelName   string `json:"method"`
	SnakeName   string `json:"snakeMethod"`
	Category    string `json:"category"`
	ReadOnly    bool   `json:"readOnly"`
	Summary     string `json:"summary"`
	Signature   string `json:"signature"`
	searchIndex string
}

// buildToolDoc derives a compact TypeScript signature and search metadata from
// an MCP tool's advertised input/output JSON Schemas.
func buildToolDoc(tool *mcp.Tool, category string) ToolDoc {
	snake := strings.TrimPrefix(tool.Name, "caido_")
	camel := snakeToCamel(snake)
	if category == "" {
		category = "other"
	}

	inSchema := schemaToMap(tool.InputSchema)
	outSchema := schemaToMap(tool.OutputSchema)

	inType, hasRequired := renderObjectFields(inSchema, 0)
	outType := renderType(outSchema, 0)
	if outType == "" {
		outType = "any"
	}

	var sig string
	if inType == "{}" {
		sig = fmt.Sprintf("caido.%s(): Promise<%s>;", camel, outType)
	} else {
		opt := "?"
		if hasRequired {
			opt = ""
		}
		sig = fmt.Sprintf("caido.%s(args%s: %s): Promise<%s>;", camel, opt, inType, outType)
	}

	summary := firstSentence(tool.Description)
	readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint

	idx := strings.ToLower(strings.Join([]string{
		tool.Name, camel, snake, category, tool.Title, tool.Description, sig,
	}, " "))

	return ToolDoc{
		MCPName:     tool.Name,
		CamelName:   camel,
		SnakeName:   snake,
		Category:    category,
		ReadOnly:    readOnly,
		Summary:     summary,
		Signature:   sig,
		searchIndex: idx,
	}
}

// snakeToCamel converts "list_requests" -> "listRequests".
func snakeToCamel(s string) string {
	parts := strings.Split(s, "_")
	if len(parts) == 0 {
		return s
	}
	var b strings.Builder
	b.WriteString(parts[0])
	for _, p := range parts[1:] {
		if p == "" {
			continue
		}
		runes := []rune(p)
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String()
}

func firstSentence(desc string) string {
	desc = strings.TrimSpace(desc)
	if desc == "" {
		return ""
	}
	if idx := strings.Index(desc, ". "); idx > 0 && idx < 180 {
		return desc[:idx+1]
	}
	if len(desc) > 180 {
		return desc[:177] + "..."
	}
	return desc
}

func schemaToMap(raw any) map[string]any {
	if raw == nil {
		return nil
	}
	if m, ok := raw.(map[string]any); ok {
		return m
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	return m
}

func renderObjectFields(schema map[string]any, depth int) (string, bool) {
	if schema == nil || depth > 3 {
		return "{}", false
	}
	props, _ := schema["properties"].(map[string]any)
	if len(props) == 0 {
		return "{}", false
	}
	reqSet := map[string]bool{}
	if reqs, ok := schema["required"].([]any); ok {
		for _, r := range reqs {
			if s, ok := r.(string); ok {
				reqSet[s] = true
			}
		}
	}
	names := slices.Sorted(maps.Keys(props))
	parts := make([]string, 0, len(names))
	hasReq := false
	for _, name := range names {
		propMap, _ := props[name].(map[string]any)
		tsType := renderType(propMap, depth+1)
		if tsType == "" {
			tsType = "any"
		}
		opt := "?"
		if reqSet[name] {
			opt = ""
			hasReq = true
		}
		parts = append(parts, fmt.Sprintf("%s%s: %s", name, opt, tsType))
	}
	return "{ " + strings.Join(parts, "; ") + " }", hasReq
}

func renderType(schema map[string]any, depth int) string {
	if schema == nil || depth > 3 {
		return "any"
	}
	if enums, ok := schema["enum"].([]any); ok && len(enums) > 0 {
		vals := make([]string, 0, len(enums))
		for _, v := range enums {
			b, err := json.Marshal(v)
			if err == nil {
				vals = append(vals, string(b))
			}
		}
		if len(vals) > 0 {
			return strings.Join(vals, " | ")
		}
	}

	typ := extractTypeName(schema["type"])
	switch typ {
	case "string":
		return "string"
	case "integer", "number":
		return "number"
	case "boolean":
		return "boolean"
	case "null":
		return "null"
	case "array":
		itemMap, _ := schema["items"].(map[string]any)
		inner := renderType(itemMap, depth+1)
		if strings.Contains(inner, " | ") {
			return "(" + inner + ")[]"
		}
		return inner + "[]"
	case "object":
		if props, ok := schema["properties"].(map[string]any); ok && len(props) > 0 {
			if depth >= 2 {
				return "Record<string, any>"
			}
			obj, _ := renderObjectFields(schema, depth)
			return obj
		}
		return "Record<string, any>"
	default:
		if _, hasProps := schema["properties"]; hasProps {
			if depth >= 2 {
				return "Record<string, any>"
			}
			obj, _ := renderObjectFields(schema, depth)
			return obj
		}
		return "any"
	}
}

func extractTypeName(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && s != "null" {
				return s
			}
		}
	}
	return ""
}
