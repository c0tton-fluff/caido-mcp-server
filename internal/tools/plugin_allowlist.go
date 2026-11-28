package tools

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// PluginAllowlist controls which plugin packages (by manifestId) and
// optionally which registered backend functions caido_call_plugin may invoke.
// A nil allowlist means plugin calls are disabled.
type PluginAllowlist struct {
	rules map[string]*pluginRule
}

type pluginRule struct {
	wildcard  bool
	functions map[string]bool
}

// ParsePluginAllowlist parses operator-supplied plugin allowlist entries.
// Each entry is either:
//   - "<manifestId>" to allow all functions on that plugin, or
//   - "<manifestId>:<function>" to allow one specific registered function
//     (repeat or comma-separate entries to allow multiple functions on the same
//     plugin, e.g. "quickssrf:createSession,quickssrf:getInteractions").
//
// Mixing a wildcard "<manifestId>" and a function-scoped "<manifestId>:<fn>"
// entry for the same plugin is rejected so an operator cannot accidentally
// widen a function allowlist.
//
// An empty slice returns (nil, nil), leaving caido_call_plugin unregistered.
func ParsePluginAllowlist(specs []string) (*PluginAllowlist, error) {
	if len(specs) == 0 {
		return nil, nil
	}

	rules := make(map[string]*pluginRule)
	for _, raw := range specs {
		for item := range strings.SplitSeq(raw, ",") {
			entry := strings.TrimSpace(item)
			if entry == "" {
				continue
			}
			manifestRaw, fn, hasColon := strings.Cut(entry, ":")
			manifest := strings.ToLower(strings.TrimSpace(manifestRaw))
			if manifest == "" || strings.ContainsAny(manifest, " \t\r\n") {
				return nil, fmt.Errorf("invalid plugin allowlist entry %q: manifestId is required", entry)
			}

			if !hasColon {
				if existing, ok := rules[manifest]; ok && !existing.wildcard {
					return nil, fmt.Errorf(
						"conflicting plugin allowlist for %q: cannot mix wildcard %q with function-scoped entries",
						manifest, manifest,
					)
				}
				rules[manifest] = &pluginRule{wildcard: true}
				continue
			}

			fn = strings.TrimSpace(fn)
			if fn == "" || strings.Contains(fn, ":") || strings.ContainsAny(fn, " \t\r\n") {
				return nil, fmt.Errorf(
					"invalid plugin allowlist entry %q: expected <manifestId>:<function>",
					entry,
				)
			}
			existing, ok := rules[manifest]
			if ok && existing.wildcard {
				return nil, fmt.Errorf(
					"conflicting plugin allowlist for %q: cannot mix wildcard %q with function-scoped %q",
					manifest, manifest, entry,
				)
			}
			if !ok {
				existing = &pluginRule{functions: make(map[string]bool)}
				rules[manifest] = existing
			}
			existing.functions[fn] = true
		}
	}

	if len(rules) == 0 {
		return nil, fmt.Errorf("plugins is set but names no plugin")
	}
	return &PluginAllowlist{rules: rules}, nil
}

// AllowsPlugin reports whether any function on manifestID may be invoked.
func (a *PluginAllowlist) AllowsPlugin(manifestID string) bool {
	if a == nil {
		return false
	}
	_, ok := a.rules[strings.ToLower(strings.TrimSpace(manifestID))]
	return ok
}

// Allows reports whether function may be invoked on manifestID. Plugin
// manifestId matching is case-insensitive; function names are case-sensitive
// to match JavaScript sdk.api.register registrations.
func (a *PluginAllowlist) Allows(manifestID, function string) bool {
	if a == nil {
		return false
	}
	rule, ok := a.rules[strings.ToLower(strings.TrimSpace(manifestID))]
	if !ok {
		return false
	}
	if rule.wildcard {
		return true
	}
	return rule.functions[function]
}

// AllowedFunctions returns the sorted function allowlist for manifestID, or
// nil when all functions on that plugin are allowed (or the plugin is absent).
func (a *PluginAllowlist) AllowedFunctions(manifestID string) []string {
	if a == nil {
		return nil
	}
	rule, ok := a.rules[strings.ToLower(strings.TrimSpace(manifestID))]
	if !ok || rule.wildcard {
		return nil
	}
	return slices.Sorted(maps.Keys(rule.functions))
}

// Summary returns a deterministic, human-readable summary of the allowlist.
func (a *PluginAllowlist) Summary() string {
	if a == nil || len(a.rules) == 0 {
		return "(none)"
	}
	keys := slices.Sorted(maps.Keys(a.rules))
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		r := a.rules[k]
		if r.wildcard {
			parts = append(parts, k)
			continue
		}
		fns := slices.Sorted(maps.Keys(r.functions))
		for _, fn := range fns {
			parts = append(parts, k+":"+fn)
		}
	}
	return strings.Join(parts, ", ")
}
