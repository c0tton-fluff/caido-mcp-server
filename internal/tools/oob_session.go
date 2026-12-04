package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	gql "github.com/Khan/genqlient/graphql"
	caido "github.com/caido-community/sdk-go"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	maxOOBTags         = 20
	maxSanitizedTagLen = 58 // leaves "-<4hex>" within 63-byte DNS label limit
	oobSinceSkewMargin = 2 * time.Second
)

const getOOBSessionQuery = `query GetOOBSession {
  oobSession {
    createdAt
    hostname
  }
}`

const createOOBSessionMutation = `mutation CreateOOBSession {
  createOOBSession {
    session {
      createdAt
      hostname
    }
    error {
      __typename
      ... on OOBUserError {
        code
        oobReason: reason
      }
      ... on PermissionDeniedUserError {
        code
        permissionReason: reason
      }
      ... on ReadOnlyUserError {
        code
      }
      ... on OtherUserError {
        code
      }
    }
  }
}`

// OOBSessionInput is the input for caido_oob_session.
type OOBSessionInput struct {
	CreateNew bool     `json:"createNew,omitempty" jsonschema:"Create a fresh OOB session instead of reusing the active one"`
	Tags      []string `json:"tags,omitempty" jsonschema:"Optional canary tags (max 20) to mint <tag>-<4hex>.<hostname> endpoints"`
}

// OOBCanary is one tagged OOB endpoint ready for payload injection.
type OOBCanary struct {
	Tag       string `json:"tag"`
	Subdomain string `json:"subdomain"`
	DNS       string `json:"dns"`
	HTTP      string `json:"http"`
	HTTPS     string `json:"https"`
}

// OOBSessionOutput is the output of caido_oob_session.
type OOBSessionOutput struct {
	Hostname  string      `json:"hostname"`
	CreatedAt string      `json:"createdAt"`
	Since     int64       `json:"since"`
	Canaries  []OOBCanary `json:"canaries,omitempty"`
}

type oobSessionNode struct {
	CreatedAt int64  `json:"createdAt"`
	Hostname  string `json:"hostname"`
}

func getOrCreateOOBSession(
	ctx context.Context, client *caido.Client, createNew bool,
) (*oobSessionNode, error) {
	if !createNew {
		var data struct {
			OOBSession *oobSessionNode `json:"oobSession"`
		}
		if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
			OpName: "GetOOBSession",
			Query:  getOOBSessionQuery,
		}, &gql.Response{Data: &data}); err != nil {
			return nil, fmt.Errorf("get OOB session: %w", err)
		}
		if data.OOBSession != nil {
			return data.OOBSession, nil
		}
	}

	var data struct {
		CreateOOBSession struct {
			Session *oobSessionNode `json:"session"`
			Error   *oobUserError   `json:"error"`
		} `json:"createOOBSession"`
	}
	if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
		OpName: "CreateOOBSession",
		Query:  createOOBSessionMutation,
	}, &gql.Response{Data: &data}); err != nil {
		return nil, fmt.Errorf("create OOB session: %w", err)
	}
	if data.CreateOOBSession.Error != nil {
		return nil, data.CreateOOBSession.Error.err("create OOB session")
	}
	if data.CreateOOBSession.Session == nil {
		return nil, fmt.Errorf("create OOB session returned empty session")
	}
	return data.CreateOOBSession.Session, nil
}

func sanitizeDNSLabel(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > maxSanitizedTagLen {
		out = strings.TrimRight(out[:maxSanitizedTagLen], "-")
	}
	return out
}

func randomHex4() (string, error) {
	var buf [2]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate canary suffix: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

func sanitizeOOBTags(rawTags []string) ([]string, error) {
	if len(rawTags) > maxOOBTags {
		return nil, fmt.Errorf("max %d tags per call (got %d)", maxOOBTags, len(rawTags))
	}
	if len(rawTags) == 0 {
		return nil, nil
	}
	out := make([]string, len(rawTags))
	for i, raw := range rawTags {
		tag := sanitizeDNSLabel(raw)
		if tag == "" {
			return nil, fmt.Errorf("tag %q has no DNS-safe characters [a-z0-9-]", raw)
		}
		out[i] = tag
	}
	return out, nil
}

func buildOOBCanaries(hostname string, tags []string) ([]OOBCanary, error) {
	if len(tags) == 0 {
		return nil, nil
	}
	canaries := make([]OOBCanary, 0, len(tags))
	for _, tag := range tags {
		suffix, err := randomHex4()
		if err != nil {
			return nil, err
		}
		sub := tag + "-" + suffix + "." + hostname
		canaries = append(canaries, OOBCanary{
			Tag:       tag,
			Subdomain: sub,
			DNS:       sub,
			HTTP:      "http://" + sub,
			HTTPS:     "https://" + sub,
		})
	}
	return canaries, nil
}

func oobSessionHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, OOBSessionInput) (*mcp.CallToolResult, OOBSessionOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input OOBSessionInput,
	) (*mcp.CallToolResult, OOBSessionOutput, error) {
		tags, err := sanitizeOOBTags(input.Tags)
		if err != nil {
			return nil, OOBSessionOutput{}, err
		}

		session, err := getOrCreateOOBSession(ctx, client, input.CreateNew)
		if err != nil {
			return nil, OOBSessionOutput{}, err
		}
		canaries, err := buildOOBCanaries(session.Hostname, tags)
		if err != nil {
			return nil, OOBSessionOutput{}, err
		}

		return nil, OOBSessionOutput{
			Hostname:  session.Hostname,
			CreatedAt: time.UnixMilli(session.CreatedAt).UTC().Format(time.RFC3339),
			// Subtract a clock-skew buffer between MCP host and Caido/OOB server.
			Since:    time.Now().Add(-oobSinceSkewMargin).UnixMilli(),
			Canaries: canaries,
		}, nil
	}
}

// RegisterOOBSessionTool registers caido_oob_session on the MCP server.
func RegisterOOBSessionTool(server *mcp.Server, client *caido.Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "caido_oob_session",
		Title: "OOB Callback Session",
		Description: "Get or create the Caido OOB callback domain (Caido 0.60+). " +
			"Pass tags to mint tagged DNS/HTTP/HTTPS canary URLs and a since timestamp for caido_oob_wait.",
		InputSchema: schemaFor[OOBSessionInput](func(s *jsonschema.Schema) {
			if p := prop(s, "tags"); p != nil {
				p.MaxItems = intPtr(maxOOBTags)
			}
		}),
		Annotations: writeAnn(false, false, false),
	}, oobSessionHandler(client))
}
