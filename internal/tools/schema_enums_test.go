package tools_test

import (
	"testing"
)

// propEnum returns properties.<name>.enum as a []string.
func propEnum(t *testing.T, schema map[string]any, name string) ([]string, bool) {
	t.Helper()
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return nil, false
	}
	p, ok := props[name].(map[string]any)
	if !ok {
		return nil, false
	}
	raw, ok := p["enum"].([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func eqStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestSchemaEnumsAdvertised asserts each closed-set param advertises exactly the
// value set its handler already accepts (handler default-rejects anything else,
// case-sensitively), so the enum adds no new rejection.
func TestSchemaEnumsAdvertised(t *testing.T) {
	// Sorted, because the enum is derived from the tamperSections table
	// (see tamper_section.go) rather than hand-listed, and that derivation
	// sorts for determinism. Kept as an independent literal on purpose: if
	// it were generated from the same table this assertion would be
	// tautological. A section added to the table fails here until it is
	// added below, which is the intended drift alarm.
	sections := []string{
		"requestAll", "requestBody", "requestFirstLine", "requestHeader",
		"requestMethod", "requestPath", "requestQuery", "requestSNI",
		"responseAll", "responseBody", "responseFirstLine", "responseHeader",
		"responseStatusCode",
	}
	protocols := []string{
		"DNS", "FTP", "HTTP", "HTTPS", "LDAP", "RESPONDER", "SMB", "SMTP",
	}
	cases := []struct {
		tool, field string
		want        []string
	}{
		{"caido_automate_task_control", "action", []string{"start", "pause", "resume", "cancel"}},
		{"caido_intercept_control", "action", []string{"pause", "resume"}},
		{"caido_run_workflow", "type", []string{"active", "convert"}},
		{"caido_list_requests", "order", []string{"asc", "desc"}},
		{"caido_list_requests", "orderBy", []string{
			"id", "createdAt", "host", "method", "path", "query",
			"fileExtension", "source", "statusCode", "roundtripTime",
			"responseLength",
		}},
		{"caido_create_tamper_rule", "section", sections},
		{"caido_update_tamper_rule", "section", sections},
		{"caido_test_tamper_rule", "section", sections},
		{"caido_get_request", "bodyEncoding", []string{"auto", "text", "base64"}},
		{"caido_get_replay_entry", "bodyEncoding", []string{"auto", "text", "base64"}},
		{"caido_oob_list", "protocol", protocols},
		{"caido_oob_wait", "protocol", protocols},
		{"caido_highlight", "kind", []string{"request", "ws_stream", "ws_message"}},
	}
	for _, c := range cases {
		schema := advertisedSchema(t, c.tool)
		got, ok := propEnum(t, schema, c.field)
		if !ok {
			t.Errorf("%s: %s has no enum", c.tool, c.field)
			continue
		}
		if !eqStrings(got, c.want) {
			t.Errorf("%s: %s enum = %v, want %v", c.tool, c.field, got, c.want)
		}
	}
}
