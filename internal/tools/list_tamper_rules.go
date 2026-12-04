package tools

import (
	"context"
	"strings"

	gql "github.com/Khan/genqlient/graphql"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const listTamperRuleCollectionsQuery = `query ListTamperRuleCollections {
  tamperRuleCollections {
    id
    name
    rules {
      id
      name
      enable { rank }
      section { __typename }
      condition {
        __typename
        ... on HTTPQL { code }
        ... on StreamQL { code }
      }
      sources
    }
  }
}`

type listTamperRuleCollectionsResp struct {
	TamperRuleCollections []struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Rules []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Enable *struct {
				Rank string `json:"rank"`
			} `json:"enable"`
			Section *struct {
				Typename string `json:"__typename"`
			} `json:"section"`
			Condition *tamperRuleCondition `json:"condition"`
			Sources   []string             `json:"sources"`
		} `json:"rules"`
	} `json:"tamperRuleCollections"`
}

type tamperRuleCondition struct {
	Typename string `json:"__typename"`
	Code     string `json:"code"`
}

// ListTamperRulesInput is the input for the list_tamper_rules tool
type ListTamperRulesInput struct{}

// TamperRuleSummary is a summary of a tamper rule
type TamperRuleSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Section is the part of the request or response the rule acts on,
	// using the same names the create/update/test tools accept.
	//
	// The operation body (mode, matcher, replacer) is deliberately not
	// surfaced: reaching it through the generated union types costs ~30
	// type assertions, and caido_test_tamper_rule answers "what does this
	// rule actually do" with ground truth instead of a static summary.
	Section   string   `json:"section,omitempty"`
	Enabled   bool     `json:"enabled"`
	Condition *string  `json:"condition,omitempty"`
	Sources   []string `json:"sources"`
}

// TamperCollectionSummary is a summary of a tamper collection
type TamperCollectionSummary struct {
	ID    string              `json:"id"`
	Name  string              `json:"name"`
	Rules []TamperRuleSummary `json:"rules"`
}

// ListTamperRulesOutput is the output of the list_tamper_rules tool
type ListTamperRulesOutput struct {
	Collections []TamperCollectionSummary `json:"collections"`
}

// listTamperRulesHandler creates the handler function
func listTamperRulesHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, ListTamperRulesInput) (*mcp.CallToolResult, ListTamperRulesOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input ListTamperRulesInput,
	) (*mcp.CallToolResult, ListTamperRulesOutput, error) {
		var data listTamperRuleCollectionsResp
		if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
			OpName: "ListTamperRuleCollections",
			Query:  listTamperRuleCollectionsQuery,
		}, &gql.Response{Data: &data}); err != nil {
			return nil, ListTamperRulesOutput{}, err
		}

		output := ListTamperRulesOutput{
			Collections: make(
				[]TamperCollectionSummary, 0,
				len(data.TamperRuleCollections),
			),
		}

		for _, c := range data.TamperRuleCollections {
			col := TamperCollectionSummary{
				ID:   c.ID,
				Name: c.Name,
				Rules: make(
					[]TamperRuleSummary, 0,
					len(c.Rules),
				),
			}

			for _, r := range c.Rules {
				enabled := r.Enable != nil
				sources := make([]string, 0, len(r.Sources))
				sources = append(sources, r.Sources...)
				sectionTypename := ""
				if r.Section != nil {
					sectionTypename = r.Section.Typename
				}

				col.Rules = append(col.Rules, TamperRuleSummary{
					ID:        r.ID,
					Name:      r.Name,
					Section:   tamperSectionFromTypename(sectionTypename),
					Enabled:   enabled,
					Condition: tamperRuleConditionToString(r.Condition),
					Sources:   sources,
				})
			}

			output.Collections = append(
				output.Collections, col,
			)
		}

		return nil, output, nil
	}
}

// tamperSectionFromTypename converts a GraphQL section __typename such as
// "TamperSectionRequestHeader" into the tool-facing section name
// "requestHeader", so a listed rule can be fed straight back into the
// create/update/test tools.
//
// Returns "" when the rule has no section, when the __typename is unknown,
// or when the section is a union member the tools do not expose (such as the
// streamWsMessage sections). Selecting only __typename avoids genqlient union
// decoding failures on TamperReplacerEnvironment or future replacer types.
func tamperSectionFromTypename(typename string) string {
	name := strings.TrimPrefix(typename, "TamperSection")
	if name == "" || name == typename {
		return ""
	}
	candidate := strings.ToLower(name[:1]) + name[1:]
	if _, ok := tamperSections[candidate]; !ok {
		return ""
	}
	return candidate
}

func tamperRuleConditionToString(cond *tamperRuleCondition) *string {
	if cond == nil || (cond.Typename != "HTTPQL" && cond.Typename != "StreamQL") {
		return nil
	}
	s := cond.Code
	return &s
}

// RegisterListTamperRulesTool registers the tool
func RegisterListTamperRulesTool(
	server *mcp.Server, client *caido.Client,
) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "caido_list_tamper_rules",
		Title: "List Tamper Rules",
		Description: `List Match & Replace (tamper) rule ` +
			`collections and their rules. Returns ` +
			`collection id/name with nested rules ` +
			`(id/name/section/enabled/condition/sources). ` +
			`Use caido_test_tamper_rule to see what a rule does to a ` +
			`given request.`,
		Annotations: readOnlyAnn(),
	}, listTamperRulesHandler(client))
}
