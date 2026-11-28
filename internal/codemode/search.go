package codemode

import (
	"maps"
	"slices"
	"strings"
)

// CategorySummary lists one registered toolset and its JS method names.
type CategorySummary struct {
	Category string   `json:"category"`
	Count    int      `json:"count"`
	Methods  []string `json:"methods"`
}

// SearchInput is the input for caido_search.
type SearchInput struct {
	Query    string `json:"query,omitempty" jsonschema:"Keywords to search tool names, descriptions, and parameters. Leave empty to list all categories and method names."`
	Category string `json:"category,omitempty" jsonschema:"Optional category filter (e.g. history, replay, websocket, race, scopes, findings, automate, intercept, tamper, workflows, environments, admin)"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Max matching tool signatures to return (default 10, max 30)"`
}

// SearchOutput is returned by caido_search.
type SearchOutput struct {
	TotalTools int               `json:"totalTools"`
	Categories []CategorySummary `json:"categories,omitempty"`
	Tools      []ToolDoc         `json:"tools,omitempty"`
	Helpers    []string          `json:"helpers,omitempty"`
}

var helperSignatures = []string{
	"caido.readResource(uri: string): Promise<string>;",
	"util.base64Encode(s: string): string;",
	"util.base64Decode(s: string): string;",
	"util.urlEncode(s: string): string;",
	"util.urlDecode(s: string): string;",
	"util.hexEncode(s: string): string;",
	"util.hexDecode(s: string): string;",
	"util.sha256(s: string): string;",
	"util.jwtDecode(token: string): { header: any; payload: any; signature: string };",
	"store.get(key: string): any;",
	"store.set(key: string, value: any): void;",
	"store.delete(key: string): boolean;",
	"store.keys(): string[];",
	"store.clear(): void;",
}

// searchDocs implements caido_search over the currently registered inner tools.
func searchDocs(docs []ToolDoc, query, category string, limit int) SearchOutput {
	query = strings.TrimSpace(query)
	category = strings.ToLower(strings.TrimSpace(category))

	if limit <= 0 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}

	// Empty query + empty category returns a compact directory of categories.
	if query == "" && category == "" {
		byCat := map[string][]string{}
		for _, d := range docs {
			byCat[d.Category] = append(byCat[d.Category], d.CamelName)
		}
		catNames := slices.Sorted(maps.Keys(byCat))
		cats := make([]CategorySummary, 0, len(catNames))
		for _, c := range catNames {
			methods := byCat[c]
			slices.Sort(methods)
			cats = append(cats, CategorySummary{
				Category: c,
				Count:    len(methods),
				Methods:  methods,
			})
		}
		return SearchOutput{
			TotalTools: len(docs),
			Categories: cats,
			Helpers:    helperSignatures,
		}
	}

	type scored struct {
		doc   ToolDoc
		score int
	}
	qLower := strings.ToLower(query)
	tokens := strings.Fields(qLower)

	var matches []scored
	for _, d := range docs {
		if category != "" && d.Category != category {
			continue
		}
		if query == "" {
			matches = append(matches, scored{doc: d, score: 1})
			continue
		}
		score := scoreToolDoc(d, qLower, tokens)
		if score > 0 {
			matches = append(matches, scored{doc: d, score: score})
		}
	}

	slices.SortFunc(matches, func(a, b scored) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.doc.CamelName, b.doc.CamelName)
	})

	if len(matches) > limit {
		matches = matches[:limit]
	}
	outTools := make([]ToolDoc, len(matches))
	for i, m := range matches {
		outTools[i] = m.doc
	}

	out := SearchOutput{
		TotalTools: len(docs),
		Tools:      outTools,
	}
	if qLower != "" && (strings.Contains(qLower, "util") ||
		strings.Contains(qLower, "jwt") ||
		strings.Contains(qLower, "base64") ||
		strings.Contains(qLower, "store") ||
		strings.Contains(qLower, "resource") ||
		strings.Contains(qLower, "helper")) {
		out.Helpers = helperSignatures
	}
	return out
}

func scoreToolDoc(d ToolDoc, qLower string, tokens []string) int {
	camelLow := strings.ToLower(d.CamelName)
	snakeLow := strings.ToLower(d.SnakeName)
	mcpLow := strings.ToLower(d.MCPName)

	score := 0
	if qLower == camelLow || qLower == snakeLow || qLower == mcpLow {
		score += 100
	} else if strings.Contains(camelLow, qLower) || strings.Contains(snakeLow, qLower) {
		score += 50
	}
	if d.Category == qLower {
		score += 30
	}
	matchedTokens := 0
	for _, tok := range tokens {
		if strings.Contains(camelLow, tok) || strings.Contains(snakeLow, tok) {
			score += 20
			matchedTokens++
		} else if d.Category == tok {
			score += 15
			matchedTokens++
		} else if strings.Contains(d.searchIndex, tok) {
			score += 10
			matchedTokens++
		}
	}
	if len(tokens) > 1 && matchedTokens == len(tokens) {
		score += 25
	}
	return score
}
