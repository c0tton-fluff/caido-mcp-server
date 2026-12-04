package tools_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// listTamperCollectionsData builds the GraphQL "data" object for the
// ListTamperRuleCollections query. Top-level key is the GraphQL field
// name "tamperRuleCollections". One rule carries an HTTPQL condition
// (enabled), the other has no condition and no enable (disabled).
func listTamperCollectionsData() map[string]any {
	return map[string]any{
		"tamperRuleCollections": []map[string]any{
			{
				"id":   "col-1",
				"name": "Default Collection",
				"rules": []map[string]any{
					{
						"id":   "rule-1",
						"name": "Rewrite Host",
						"condition": map[string]any{
							"__typename": "HTTPQL",
							"code":       "req.host.eq:\"a.com\"",
						},
						"sources": []string{"INTERCEPT", "REPLAY"},
						"enable":  map[string]any{"rank": "a0"},
						"section": map[string]any{
							"__typename": "TamperSectionRequestHeader",
							"operation": map[string]any{
								"__typename": "TamperOperationHeaderUpdate",
								"matcher":    map[string]any{"name": "X-Request-ID"},
								"replacer": map[string]any{
									"__typename": "TamperReplacerTerm",
									"term":       "fixed",
								},
							},
						},
					},
					{
						"id":        "rule-2",
						"name":      "Disabled Rule",
						"sources":   []string{},
						"enable":    nil,
						"condition": nil,
						"section":   nil,
					},
				},
			},
		},
	}
}

func TestListTamperRulesTool(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(*testutil.MockHandler)
		wantErr     bool
		wantCols    int
		wantRules   int
		wantRule1On bool
	}{
		{
			name: "returns collections with nested rules",
			setup: func(m *testutil.MockHandler) {
				m.On("ListTamperRuleCollections", listTamperCollectionsData())
			},
			wantCols:    1,
			wantRules:   2,
			wantRule1On: true,
		},
		{
			name:    "graphql error when no mock registered",
			setup:   func(m *testutil.MockHandler) {},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterListTamperRulesTool(s, c)
			})
			env.Mock.ValidateAgainstSchema()
			tt.setup(env.Mock)

			result := env.CallTool(t, "caido_list_tamper_rules", map[string]any{})

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.ListTamperRulesOutput](t, result)
			if len(out.Collections) != tt.wantCols {
				t.Fatalf("want %d collections, got %d", tt.wantCols, len(out.Collections))
			}
			col := out.Collections[0]
			if col.ID != "col-1" || col.Name != "Default Collection" {
				t.Fatalf("unexpected collection: %+v", col)
			}
			if len(col.Rules) != tt.wantRules {
				t.Fatalf("want %d rules, got %d", tt.wantRules, len(col.Rules))
			}
			if col.Rules[0].Enabled != tt.wantRule1On {
				t.Fatalf("rule[0] enabled = %v, want %v", col.Rules[0].Enabled, tt.wantRule1On)
			}
			if col.Rules[0].Condition == nil || *col.Rules[0].Condition != "req.host.eq:\"a.com\"" {
				t.Fatalf("rule[0] condition = %v, want HTTPQL code", col.Rules[0].Condition)
			}
			// Section comes from the GraphQL __typename and must arrive as
			// the tool-facing name, so a listed rule can be fed straight
			// back into create/update/test.
			if col.Rules[0].Section != "requestHeader" {
				t.Fatalf(
					"rule[0] section = %q, want %q",
					col.Rules[0].Section, "requestHeader",
				)
			}
			if col.Rules[1].Section != "" {
				t.Fatalf(
					"rule[1] has no section; got %q", col.Rules[1].Section,
				)
			}
			if col.Rules[1].Enabled {
				t.Fatal("rule[1] should be disabled (no enable)")
			}
			if col.Rules[1].Condition != nil {
				t.Fatalf("rule[1] condition should be nil, got %v", *col.Rules[1].Condition)
			}
		})
	}

	t.Run("handles TamperReplacerEnvironment and unknown section typename cleanly", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterListTamperRulesTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("ListTamperRuleCollections", map[string]any{
			"tamperRuleCollections": []map[string]any{
				{
					"id":   "col-env",
					"name": "Env Rules",
					"rules": []map[string]any{
						{
							"id":      "rule-env",
							"name":    "Inject Bearer",
							"sources": []string{"REPLAY"},
							"enable":  map[string]any{"rank": "a0"},
							"section": map[string]any{
								"__typename": "TamperSectionRequestHeader",
								"operation": map[string]any{
									"__typename": "TamperOperationHeaderUpdate",
									"matcher":    map[string]any{"name": "Authorization"},
									"replacer": map[string]any{
										"__typename":   "TamperReplacerEnvironment",
										"variableName": "BEARER_SECRET",
									},
								},
							},
							"condition": nil,
						},
						{
							"id":      "rule-future",
							"name":    "Future Section",
							"sources": []string{},
							"enable":  nil,
							"section": map[string]any{
								"__typename": "TamperSectionFutureUnknown",
							},
							"condition": nil,
						},
					},
				},
			},
		})

		result := env.CallTool(t, "caido_list_tamper_rules", map[string]any{})
		if result.IsError {
			t.Fatalf("unexpected error: %s", contentText(result))
		}
		out := testutil.UnmarshalToolResult[tools.ListTamperRulesOutput](t, result)
		if len(out.Collections) != 1 || len(out.Collections[0].Rules) != 2 {
			t.Fatalf("unexpected output: %+v", out)
		}
		r0 := out.Collections[0].Rules[0]
		if r0.Section != "requestHeader" || !r0.Enabled {
			t.Fatalf("rule[0] = %+v, want section=requestHeader enabled=true", r0)
		}
		r1 := out.Collections[0].Rules[1]
		if r1.Section != "" || r1.Enabled {
			t.Fatalf("rule[1] = %+v, want section=\"\" enabled=false", r1)
		}
	})
}

func TestCreateTamperRuleTool(t *testing.T) {
	// createTamperRuleData: top-level key is the mutation field
	// "createTamperRule" with the rule/error payload shape declared
	// in create_tamper_rule.go's createTamperRuleResp.
	okData := map[string]any{
		"createTamperRule": map[string]any{
			"error": nil,
			"rule":  map[string]any{"id": "rule-99", "name": "New Rule"},
		},
	}
	errData := map[string]any{
		"createTamperRule": map[string]any{
			"error": map[string]any{"__typename": "InvalidRegexUserError"},
			"rule":  nil,
		},
	}

	tests := []struct {
		name    string
		args    map[string]any
		setup   func(*testutil.MockHandler)
		wantErr bool
		wantID  string
	}{
		{
			name: "creates rule and returns id/name",
			args: map[string]any{
				"collection_id": "col-1",
				"name":          "New Rule",
				"section":       "requestHeader",
				"match":         "X-Foo",
				"replace":       "X-Bar",
			},
			setup: func(m *testutil.MockHandler) {
				m.On("CreateTamperRule", okData)
			},
			wantID: "rule-99",
		},
		{
			name: "rejects name over 200 chars",
			args: map[string]any{
				"collection_id": "col-1",
				"name":          strings.Repeat("a", 201),
				"section":       "requestHeader",
			},
			setup:   func(m *testutil.MockHandler) {},
			wantErr: true,
		},
		{
			name: "rejects unknown section",
			args: map[string]any{
				"collection_id": "col-1",
				"name":          "Bad Section",
				"section":       "notASection",
			},
			setup:   func(m *testutil.MockHandler) {},
			wantErr: true,
		},
		{
			name: "graphql payload error surfaces",
			args: map[string]any{
				"collection_id": "col-1",
				"name":          "Bad Regex",
				"section":       "requestHeader",
				"match":         "[",
			},
			setup: func(m *testutil.MockHandler) {
				m.On("CreateTamperRule", errData)
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterCreateTamperRuleTool(s, c)
			})
			tt.setup(env.Mock)

			result := env.CallTool(t, "caido_create_tamper_rule", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.CreateTamperRuleOutput](t, result)
			if out.ID != tt.wantID {
				t.Fatalf("want id %q, got %q", tt.wantID, out.ID)
			}
			if out.Name != "New Rule" {
				t.Fatalf("want name %q, got %q", "New Rule", out.Name)
			}
		})
	}
}

func TestUpdateTamperRuleTool(t *testing.T) {
	// updateTamperRuleData: top-level key is the mutation field
	// "updateTamperRule" matching update_tamper_rule.go's
	// updateTamperRuleResp.
	okData := map[string]any{
		"updateTamperRule": map[string]any{
			"error": nil,
			"rule":  map[string]any{"id": "rule-1", "name": "Renamed Rule"},
		},
	}
	errData := map[string]any{
		"updateTamperRule": map[string]any{
			"error": map[string]any{"__typename": "UnknownIdUserError"},
			"rule":  nil,
		},
	}

	tests := []struct {
		name    string
		args    map[string]any
		setup   func(*testutil.MockHandler)
		wantErr bool
	}{
		{
			name: "updates rule and returns id/name",
			args: map[string]any{
				"id":      "rule-1",
				"name":    "Renamed Rule",
				"section": "responseBody",
				"match":   "secret",
				"replace": "REDACTED",
			},
			setup: func(m *testutil.MockHandler) {
				m.On("UpdateTamperRule", okData)
			},
		},
		{
			name: "rejects name over 200 chars",
			args: map[string]any{
				"id":      "rule-1",
				"name":    strings.Repeat("b", 201),
				"section": "responseBody",
			},
			setup:   func(m *testutil.MockHandler) {},
			wantErr: true,
		},
		{
			name: "graphql payload error surfaces",
			args: map[string]any{
				"id":      "missing-id",
				"name":    "Whatever",
				"section": "responseBody",
			},
			setup: func(m *testutil.MockHandler) {
				m.On("UpdateTamperRule", errData)
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterUpdateTamperRuleTool(s, c)
			})
			tt.setup(env.Mock)

			result := env.CallTool(t, "caido_update_tamper_rule", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.UpdateTamperRuleOutput](t, result)
			if out.ID != "rule-1" || out.Name != "Renamed Rule" {
				t.Fatalf("unexpected output: %+v", out)
			}
		})
	}
}

func TestToggleTamperRuleTool(t *testing.T) {
	// toggleData: top-level key "toggleTamperRule". The SDK Error field
	// is json:"-" (custom oneof unmarshal), so the success mock only
	// provides "rule"; enable={rank} => enabled, enable=null => disabled.
	enabledData := map[string]any{
		"toggleTamperRule": map[string]any{
			"rule": map[string]any{
				"id":     "rule-1",
				"name":   "Rule One",
				"enable": map[string]any{"rank": "a0"},
			},
		},
	}
	disabledData := map[string]any{
		"toggleTamperRule": map[string]any{
			"rule": map[string]any{
				"id":     "rule-1",
				"name":   "Rule One",
				"enable": nil,
			},
		},
	}

	tests := []struct {
		name        string
		args        map[string]any
		setup       func(*testutil.MockHandler)
		wantErr     bool
		wantEnabled bool
	}{
		{
			name: "enables rule",
			args: map[string]any{"id": "rule-1", "enabled": true},
			setup: func(m *testutil.MockHandler) {
				m.On("ToggleTamperRule", enabledData)
			},
			wantEnabled: true,
		},
		{
			name: "disables rule",
			args: map[string]any{"id": "rule-1", "enabled": false},
			setup: func(m *testutil.MockHandler) {
				m.On("ToggleTamperRule", disabledData)
			},
			wantEnabled: false,
		},
		{
			name:    "graphql error when no mock registered",
			args:    map[string]any{"id": "rule-1", "enabled": true},
			setup:   func(m *testutil.MockHandler) {},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterToggleTamperRuleTool(s, c)
			})
			tt.setup(env.Mock)

			result := env.CallTool(t, "caido_toggle_tamper_rule", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.ToggleTamperRuleOutput](t, result)
			if out.ID != "rule-1" || out.Name != "Rule One" {
				t.Fatalf("unexpected output: %+v", out)
			}
			if out.Enabled != tt.wantEnabled {
				t.Fatalf("enabled = %v, want %v", out.Enabled, tt.wantEnabled)
			}
		})
	}
}

func TestDeleteTamperRuleTool(t *testing.T) {
	tests := []struct {
		name      string
		args      map[string]any
		setup     func(*testutil.MockHandler)
		wantErr   bool
		wantDelID string
	}{
		{
			name: "deletes rule and returns deleted id",
			args: map[string]any{"id": "rule-1"},
			setup: func(m *testutil.MockHandler) {
				// Top-level key "deleteTamperRule" with deletedId
				// (DeleteTamperRuleResponse / DeleteTamperRulePayload).
				m.On("DeleteTamperRule", map[string]any{
					"deleteTamperRule": map[string]any{"deletedId": "rule-1"},
				})
			},
			wantDelID: "rule-1",
		},
		{
			name: "errors when deletedId is null",
			args: map[string]any{"id": "rule-1"},
			setup: func(m *testutil.MockHandler) {
				m.On("DeleteTamperRule", map[string]any{
					"deleteTamperRule": map[string]any{"deletedId": nil},
				})
			},
			wantErr: true,
		},
		{
			name:    "graphql error when no mock registered",
			args:    map[string]any{"id": "rule-1"},
			setup:   func(m *testutil.MockHandler) {},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
				tools.RegisterDeleteTamperRuleTool(s, c)
			})
			tt.setup(env.Mock)

			result := env.CallTool(t, "caido_delete_tamper_rule", tt.args)

			if tt.wantErr {
				if !result.IsError {
					t.Fatal("expected error result")
				}
				return
			}
			if result.IsError {
				t.Fatalf("unexpected error: %v", result.Content)
			}

			out := testutil.UnmarshalToolResult[tools.DeleteTamperRuleOutput](t, result)
			if out.DeletedID != tt.wantDelID {
				t.Fatalf("want deleted_id %q, got %q", tt.wantDelID, out.DeletedID)
			}
		})
	}
}

func TestTamperEnvVarReplacer(t *testing.T) {
	t.Run("create_tamper_rule emits environment variableName across modes", func(t *testing.T) {
		cases := []struct {
			name   string
			op     map[string]any
			wantOp string
		}{
			{
				name:   "add",
				op:     map[string]any{"kind": "add", "name": "Authorization", "env_var": "AUTH_TOKEN"},
				wantOp: "add",
			},
			{
				name:   "updateValue",
				op:     map[string]any{"kind": "updateValue", "name": "X-API-Key", "env_var": "API_KEY"},
				wantOp: "update",
			},
			{
				name:   "updateRaw",
				op:     map[string]any{"kind": "updateRaw", "match": "TOKEN_PLACEHOLDER", "env_var": "SECRET"},
				wantOp: "raw",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
					tools.RegisterCreateTamperRuleTool(s, c)
				})
				env.Mock.ValidateAgainstSchema()
				env.Mock.On("CreateTamperRule", map[string]any{
					"createTamperRule": map[string]any{
						"error": nil,
						"rule":  map[string]any{"id": "rule-env", "name": "Env Rule"},
					},
				})

				res := env.CallTool(t, "caido_create_tamper_rule", map[string]any{
					"collection_id": "col-1",
					"name":          "Env Rule",
					"section":       "requestHeader",
					"operation":     tc.op,
				})
				if res.IsError {
					t.Fatalf("unexpected error: %v", res.Content)
				}

				vars := env.Mock.LastVariables("CreateTamperRule")
				inputMap, _ := vars["input"].(map[string]any)
				sectionMap, _ := inputMap["section"].(map[string]any)
				hdr, _ := sectionMap["requestHeader"].(map[string]any)
				opMap, _ := hdr["operation"].(map[string]any)
				opBody, _ := opMap[tc.wantOp].(map[string]any)
				replacer, _ := opBody["replacer"].(map[string]any)
				if len(replacer) != 1 {
					t.Fatalf("replacer must have 1 oneof key, got %v", replacer)
				}
				envObj, ok := replacer["environment"].(map[string]any)
				if !ok || envObj["variableName"] != tc.op["env_var"] {
					t.Fatalf("replacer = %#v, want environment.variableName=%q", replacer, tc.op["env_var"])
				}
			})
		}
	})

	t.Run("update_tamper_rule emits environment variableName", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterUpdateTamperRuleTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("UpdateTamperRule", map[string]any{
			"updateTamperRule": map[string]any{
				"error": nil,
				"rule":  map[string]any{"id": "rule-1", "name": "Updated"},
			},
		})

		res := env.CallTool(t, "caido_update_tamper_rule", map[string]any{
			"id":      "rule-1",
			"name":    "Updated",
			"section": "requestHeader",
			"operation": map[string]any{
				"kind":    "updateValue",
				"name":    "Authorization",
				"env_var": "BEARER_SECRET",
			},
		})
		if res.IsError {
			t.Fatalf("unexpected error: %v", res.Content)
		}

		vars := env.Mock.LastVariables("UpdateTamperRule")
		inputMap, _ := vars["input"].(map[string]any)
		sectionMap, _ := inputMap["section"].(map[string]any)
		hdr, _ := sectionMap["requestHeader"].(map[string]any)
		opMap, _ := hdr["operation"].(map[string]any)
		updateBody, _ := opMap["update"].(map[string]any)
		replacer, _ := updateBody["replacer"].(map[string]any)
		envObj, ok := replacer["environment"].(map[string]any)
		if !ok || envObj["variableName"] != "BEARER_SECRET" {
			t.Fatalf("replacer = %#v, want environment.variableName=BEARER_SECRET", replacer)
		}
	})

	t.Run("test_tamper_rule redacts SECRET env_var in header by default", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "")
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterTestTamperRuleTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("ResolveTamperEnvVar", map[string]any{
			"environmentContext": map[string]any{
				"selected": map[string]any{
					"variables": []map[string]any{
						{"name": "BEARER_SECRET", "kind": "SECRET"},
					},
				},
				"global": nil,
			},
		})
		encoded := base64.StdEncoding.EncodeToString([]byte("GET / HTTP/1.1\r\nAuthorization: [REDACTED:BEARER_SECRET]\r\n\r\n"))
		env.Mock.On("TestTamperRule", map[string]any{
			"testTamperRule": map[string]any{
				"error": nil,
				"raw":   encoded,
			},
		})

		res := env.CallTool(t, "caido_test_tamper_rule", map[string]any{
			"raw":     "GET / HTTP/1.1\r\nAuthorization: old\r\n\r\n",
			"section": "requestHeader",
			"operation": map[string]any{
				"kind":    "updateValue",
				"name":    "Authorization",
				"env_var": "BEARER_SECRET",
			},
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		if env.Mock.Calls("ResolveTamperEnvVar") != 1 {
			t.Fatalf("ResolveTamperEnvVar calls = %d, want 1", env.Mock.Calls("ResolveTamperEnvVar"))
		}

		vars := env.Mock.LastVariables("TestTamperRule")
		inputMap, _ := vars["input"].(map[string]any)
		sectionMap, _ := inputMap["section"].(map[string]any)
		hdr, _ := sectionMap["requestHeader"].(map[string]any)
		opMap, _ := hdr["operation"].(map[string]any)
		updateBody, _ := opMap["update"].(map[string]any)
		replacer, _ := updateBody["replacer"].(map[string]any)
		if _, hasEnv := replacer["environment"]; hasEnv {
			t.Fatalf("SECRET env_var must not send environment replacer, got %#v", replacer)
		}
		termObj, ok := replacer["term"].(map[string]any)
		if !ok || termObj["term"] != "[REDACTED:BEARER_SECRET]" {
			t.Fatalf("replacer = %#v, want term=[REDACTED:BEARER_SECRET]", replacer)
		}

		out := testutil.UnmarshalToolResult[tools.TestTamperRuleOutput](t, res)
		if !out.Changed {
			t.Fatal("expected changed=true")
		}
		if !strings.Contains(out.Raw, "Authorization: [REDACTED]") {
			t.Fatalf("expected redacted Authorization header, got %q", out.Raw)
		}
	})

	t.Run("test_tamper_rule redacts SECRET env_var in requestBody by default", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "")
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterTestTamperRuleTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("ResolveTamperEnvVar", map[string]any{
			"environmentContext": map[string]any{
				"selected": map[string]any{
					"variables": []map[string]any{
						{"name": "BODY_SECRET", "kind": "SECRET"},
					},
				},
				"global": nil,
			},
		})
		encoded := base64.StdEncoding.EncodeToString([]byte("POST / HTTP/1.1\r\nHost: a.com\r\n\r\ntoken=[REDACTED:BODY_SECRET]"))
		env.Mock.On("TestTamperRule", map[string]any{
			"testTamperRule": map[string]any{
				"error": nil,
				"raw":   encoded,
			},
		})

		res := env.CallTool(t, "caido_test_tamper_rule", map[string]any{
			"raw":     "POST / HTTP/1.1\r\nHost: a.com\r\n\r\ntoken=PLACEHOLDER",
			"section": "requestBody",
			"operation": map[string]any{
				"kind":    "updateRaw",
				"match":   "PLACEHOLDER",
				"env_var": "BODY_SECRET",
			},
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}

		vars := env.Mock.LastVariables("TestTamperRule")
		inputMap, _ := vars["input"].(map[string]any)
		sectionMap, _ := inputMap["section"].(map[string]any)
		bodySec, _ := sectionMap["requestBody"].(map[string]any)
		opMap, _ := bodySec["operation"].(map[string]any)
		rawBody, _ := opMap["raw"].(map[string]any)
		replacer, _ := rawBody["replacer"].(map[string]any)
		if _, hasEnv := replacer["environment"]; hasEnv {
			t.Fatalf("SECRET env_var must not send environment replacer, got %#v", replacer)
		}
		termObj, ok := replacer["term"].(map[string]any)
		if !ok || termObj["term"] != "[REDACTED:BODY_SECRET]" {
			t.Fatalf("replacer = %#v, want term=[REDACTED:BODY_SECRET]", replacer)
		}

		out := testutil.UnmarshalToolResult[tools.TestTamperRuleOutput](t, res)
		if !out.Changed {
			t.Fatal("expected changed=true")
		}
		if !strings.Contains(out.Raw, "token=[REDACTED:BODY_SECRET]") {
			t.Fatalf("expected body to show [REDACTED:BODY_SECRET], got %q", out.Raw)
		}
	})

	t.Run("test_tamper_rule sends environment for PLAIN env_var and still redacts raw headers", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "")
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterTestTamperRuleTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("ResolveTamperEnvVar", map[string]any{
			"environmentContext": map[string]any{
				"selected": nil,
				"global": map[string]any{
					"variables": []map[string]any{
						{"name": "PLAIN_VAL", "kind": "PLAIN"},
					},
				},
			},
		})
		encoded := base64.StdEncoding.EncodeToString([]byte("GET / HTTP/1.1\r\nAuthorization: Bearer topsecret\r\nX-Tag: plain-ok\r\n\r\n"))
		env.Mock.On("TestTamperRule", map[string]any{
			"testTamperRule": map[string]any{
				"error": nil,
				"raw":   encoded,
			},
		})

		res := env.CallTool(t, "caido_test_tamper_rule", map[string]any{
			"raw":     "GET / HTTP/1.1\r\nAuthorization: Bearer topsecret\r\nX-Tag: old\r\n\r\n",
			"section": "requestHeader",
			"operation": map[string]any{
				"kind":    "updateValue",
				"name":    "X-Tag",
				"env_var": "PLAIN_VAL",
			},
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}

		vars := env.Mock.LastVariables("TestTamperRule")
		inputMap, _ := vars["input"].(map[string]any)
		sectionMap, _ := inputMap["section"].(map[string]any)
		hdr, _ := sectionMap["requestHeader"].(map[string]any)
		opMap, _ := hdr["operation"].(map[string]any)
		updateBody, _ := opMap["update"].(map[string]any)
		replacer, _ := updateBody["replacer"].(map[string]any)
		envObj, ok := replacer["environment"].(map[string]any)
		if !ok || envObj["variableName"] != "PLAIN_VAL" {
			t.Fatalf("replacer = %#v, want environment.variableName=PLAIN_VAL", replacer)
		}

		out := testutil.UnmarshalToolResult[tools.TestTamperRuleOutput](t, res)
		if !out.Changed {
			t.Fatal("expected changed=true")
		}
		if strings.Contains(out.Raw, "topsecret") || !strings.Contains(out.Raw, "Authorization: [REDACTED]") {
			t.Fatalf("expected Authorization header redacted, got %q", out.Raw)
		}
		if !strings.Contains(out.Raw, "X-Tag: plain-ok") {
			t.Fatalf("expected X-Tag preserved, got %q", out.Raw)
		}
	})

	t.Run("test_tamper_rule allows SECRET env_var and unredacted raw when CAIDO_ALLOW_SENSITIVE_HEADERS=true", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "true")
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterTestTamperRuleTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("ResolveTamperEnvVar", map[string]any{
			"environmentContext": map[string]any{
				"selected": map[string]any{
					"variables": []map[string]any{
						{"name": "BEARER_SECRET", "kind": "SECRET"},
					},
				},
				"global": nil,
			},
		})
		encoded := base64.StdEncoding.EncodeToString([]byte("GET / HTTP/1.1\r\nAuthorization: secret\r\n\r\n"))
		env.Mock.On("TestTamperRule", map[string]any{
			"testTamperRule": map[string]any{
				"error": nil,
				"raw":   encoded,
			},
		})

		res := env.CallTool(t, "caido_test_tamper_rule", map[string]any{
			"raw":     "GET / HTTP/1.1\r\nAuthorization: old\r\n\r\n",
			"section": "requestHeader",
			"operation": map[string]any{
				"kind":    "updateValue",
				"name":    "Authorization",
				"env_var": "BEARER_SECRET",
			},
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}

		vars := env.Mock.LastVariables("TestTamperRule")
		inputMap, _ := vars["input"].(map[string]any)
		sectionMap, _ := inputMap["section"].(map[string]any)
		hdr, _ := sectionMap["requestHeader"].(map[string]any)
		opMap, _ := hdr["operation"].(map[string]any)
		updateBody, _ := opMap["update"].(map[string]any)
		replacer, _ := updateBody["replacer"].(map[string]any)
		envObj, ok := replacer["environment"].(map[string]any)
		if !ok || envObj["variableName"] != "BEARER_SECRET" {
			t.Fatalf("replacer = %#v, want environment.variableName=BEARER_SECRET", replacer)
		}

		out := testutil.UnmarshalToolResult[tools.TestTamperRuleOutput](t, res)
		if !out.Changed || !strings.Contains(out.Raw, "Authorization: secret") {
			t.Fatalf("expected changed=true and unredacted Authorization, got %+v", out)
		}
	})

	t.Run("test_tamper_rule rejects unknown env_var without calling TestTamperRule", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "")
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterTestTamperRuleTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("ResolveTamperEnvVar", map[string]any{
			"environmentContext": map[string]any{
				"selected": map[string]any{
					"variables": []map[string]any{
						{"name": "OTHER_VAR", "kind": "PLAIN"},
					},
				},
				"global": map[string]any{
					"variables": []map[string]any{},
				},
			},
		})

		res := env.CallTool(t, "caido_test_tamper_rule", map[string]any{
			"raw":     "GET / HTTP/1.1\r\nHost: a.com\r\n\r\n",
			"section": "requestHeader",
			"operation": map[string]any{
				"kind":    "add",
				"name":    "X-Auth",
				"env_var": "TYPO_VAR",
			},
		})
		if !res.IsError {
			t.Fatal("expected error for unknown env_var")
		}
		if !strings.Contains(contentText(res), "not found in active or global Caido environment") {
			t.Fatalf("unexpected error text: %s", contentText(res))
		}
		if env.Mock.Calls("TestTamperRule") != 0 {
			t.Fatalf("TestTamperRule must not be called, got %d calls", env.Mock.Calls("TestTamperRule"))
		}
	})

	t.Run("test_tamper_rule fails closed when ResolveTamperEnvVar errors", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "")
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterTestTamperRuleTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		// No ResolveTamperEnvVar mock registered -> GraphQL error.
		res := env.CallTool(t, "caido_test_tamper_rule", map[string]any{
			"raw":     "GET / HTTP/1.1\r\nHost: a.com\r\n\r\n",
			"section": "requestHeader",
			"operation": map[string]any{
				"kind":    "add",
				"name":    "X-Auth",
				"env_var": "BEARER_SECRET",
			},
		})
		if !res.IsError {
			t.Fatal("expected error when ResolveTamperEnvVar fails")
		}
		if env.Mock.Calls("TestTamperRule") != 0 {
			t.Fatalf("TestTamperRule must not be called, got %d calls", env.Mock.Calls("TestTamperRule"))
		}
	})

	t.Run("test_tamper_rule redacts Authorization and Cookie in non-env_var responses by default", func(t *testing.T) {
		t.Setenv("CAIDO_ALLOW_SENSITIVE_HEADERS", "")
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterTestTamperRuleTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		rawIn := "GET / HTTP/1.1\r\nHost: a.com\r\nAuthorization: Bearer topsecret\r\nCookie: sid=abc\r\nX-ID: 1\r\n\r\n"
		rawOut := "GET / HTTP/1.1\r\nHost: a.com\r\nAuthorization: Bearer topsecret\r\nCookie: sid=abc\r\nX-ID: 2\r\n\r\n"
		env.Mock.On("TestTamperRule", map[string]any{
			"testTamperRule": map[string]any{
				"error": nil,
				"raw":   base64.StdEncoding.EncodeToString([]byte(rawOut)),
			},
		})

		res := env.CallTool(t, "caido_test_tamper_rule", map[string]any{
			"raw":     rawIn,
			"section": "requestHeader",
			"operation": map[string]any{
				"kind":  "updateValue",
				"name":  "X-ID",
				"value": "2",
			},
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.TestTamperRuleOutput](t, res)
		if !out.Changed {
			t.Fatal("expected changed=true")
		}
		if strings.Contains(out.Raw, "topsecret") || strings.Contains(out.Raw, "sid=abc") {
			t.Fatalf("sensitive headers leaked: %q", out.Raw)
		}
		if !strings.Contains(out.Raw, "Authorization: [REDACTED]") || !strings.Contains(out.Raw, "Cookie: [REDACTED]") {
			t.Fatalf("missing [REDACTED] markers: %q", out.Raw)
		}
		if !strings.Contains(out.Raw, "X-ID: 2") {
			t.Fatalf("expected X-ID: 2 preserved, got %q", out.Raw)
		}
	})

	t.Run("rejects env_var combined with other replacers or on remove", func(t *testing.T) {
		cases := []struct {
			name string
			op   map[string]any
		}{
			{
				name: "env_var with value",
				op: map[string]any{
					"kind": "updateValue", "name": "X-A", "value": "x", "env_var": "SECRET",
				},
			},
			{
				name: "env_var with workflow_id",
				op: map[string]any{
					"kind": "add", "name": "X-A", "workflow_id": "wf-1", "env_var": "SECRET",
				},
			},
			{
				name: "env_var with value and workflow_id",
				op: map[string]any{
					"kind": "updateRaw", "match": "foo", "value": "x", "workflow_id": "wf-1", "env_var": "SECRET",
				},
			},
			{
				name: "env_var on remove",
				op: map[string]any{
					"kind": "remove", "name": "X-A", "env_var": "SECRET",
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
					tools.RegisterCreateTamperRuleTool(s, c)
				})
				res := env.CallTool(t, "caido_create_tamper_rule", map[string]any{
					"collection_id": "col-1",
					"name":          "Conflict",
					"section":       "requestHeader",
					"operation":     tc.op,
				})
				if !res.IsError {
					t.Fatalf("expected error for %s, got success", tc.name)
				}
			})
		}
	})
}
