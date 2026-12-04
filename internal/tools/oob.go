package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	gql "github.com/Khan/genqlient/graphql"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/auth"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/gqlsub"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/httputil"
	caido "github.com/caido-community/sdk-go"
)

const (
	defaultOOBBodyLimit = httputil.DefaultBodyLimit
	maxOOBBodyLimit     = 65536
)

var oobProtocols = []string{
	"DNS", "FTP", "HTTP", "HTTPS", "LDAP", "RESPONDER", "SMB", "SMTP",
}

const oobInteractionFields = `
  id
  fullId
  protocol
  remoteAddress
  timestamp
  rawRequest
  rawResponse
  metadata {
    __typename
    ... on OOBInteractionMetadataDns {
      queryType
    }
    ... on OOBInteractionMetadataSmtp {
      from
    }
  }
`

const listOOBInteractionsQuery = `query ListOOBInteractions($after: String, $before: String, $first: Int, $last: Int) {
  oobInteractions(after: $after, before: $before, first: $first, last: $last) {
    count {
      value
    }
    edges {
      cursor
      node {` + oobInteractionFields + `      }
    }
    pageInfo {
      hasNextPage
      hasPreviousPage
      startCursor
      endCursor
    }
  }
}`

type oobUserError struct {
	Typename         string `json:"__typename"`
	Code             string `json:"code"`
	Reason           string `json:"reason,omitempty"`
	OOBReason        string `json:"oobReason,omitempty"`
	PermissionReason string `json:"permissionReason,omitempty"`
}

func (e *oobUserError) err(op string) error {
	if e == nil {
		return nil
	}
	reason := e.Reason
	if reason == "" {
		reason = e.OOBReason
	}
	if reason == "" {
		reason = e.PermissionReason
	}
	if reason != "" {
		return fmt.Errorf("%s failed (%s: %s, %s)", op, e.Typename, e.Code, reason)
	}
	if e.Code != "" {
		return fmt.Errorf("%s failed (%s: %s)", op, e.Typename, e.Code)
	}
	return fmt.Errorf("%s failed (%s)", op, e.Typename)
}

type oobInteractionMetadata struct {
	Typename  string `json:"__typename"`
	QueryType string `json:"queryType,omitempty"`
	From      string `json:"from,omitempty"`
}

type oobInteractionNode struct {
	ID            string                  `json:"id"`
	FullID        string                  `json:"fullId"`
	Protocol      string                  `json:"protocol"`
	RemoteAddress string                  `json:"remoteAddress"`
	Timestamp     int64                   `json:"timestamp"`
	RawRequest    string                  `json:"rawRequest"`
	RawResponse   *string                 `json:"rawResponse"`
	Metadata      *oobInteractionMetadata `json:"metadata"`
}

type oobInteractionEdge struct {
	Cursor string             `json:"cursor"`
	Node   oobInteractionNode `json:"node"`
}

type oobInteractionConnection struct {
	Count struct {
		Value int `json:"value"`
	} `json:"count"`
	Edges    []oobInteractionEdge `json:"edges"`
	PageInfo struct {
		HasNextPage     bool    `json:"hasNextPage"`
		HasPreviousPage bool    `json:"hasPreviousPage"`
		StartCursor     *string `json:"startCursor"`
		EndCursor       *string `json:"endCursor"`
	} `json:"pageInfo"`
}

func wrapOOBError(op string, err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "Operation error") {
		return fmt.Errorf("%s: %w (ensure a Caido project is selected via caido_select_project)", op, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func fetchOOBInteractionsPageBack(
	ctx context.Context, client *caido.Client, before string, last int,
) (oobInteractionConnection, error) {
	vars := map[string]any{"last": last}
	if before != "" {
		vars["before"] = before
	}
	var data struct {
		OOBInteractions oobInteractionConnection `json:"oobInteractions"`
	}
	if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
		OpName:    "ListOOBInteractions",
		Query:     listOOBInteractionsQuery,
		Variables: vars,
	}, &gql.Response{Data: &data}); err != nil {
		return oobInteractionConnection{}, wrapOOBError("list OOB interactions", err)
	}
	return data.OOBInteractions, nil
}

// OOBInteractionSummary is a compact, redacted representation of one Caido
// Out-of-Band interaction.
type OOBInteractionSummary struct {
	ID            string `json:"id"`
	FullID        string `json:"fullId"`
	MatchedTag    string `json:"matchedTag,omitempty"`
	Protocol      string `json:"protocol"`
	RemoteAddress string `json:"remoteAddress"`
	Timestamp     int64  `json:"timestamp"`
	CreatedAt     string `json:"createdAt"`
	DNSQueryType  string `json:"dnsQueryType,omitempty"`
	SMTPFrom      string `json:"smtpFrom,omitempty"`
	RawRequest    string `json:"rawRequest,omitempty"`
	RawResponse   string `json:"rawResponse,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
}

func validateOOBProtocol(protocol string) error {
	if protocol == "" {
		return nil
	}
	if !slices.Contains(oobProtocols, protocol) {
		return fmt.Errorf(
			"protocol must be one of [%s], got %q",
			strings.Join(oobProtocols, " "), protocol,
		)
	}
	return nil
}

func matchesOOBFilter(node oobInteractionNode, protocol, tag string) bool {
	if protocol != "" && node.Protocol != protocol {
		return false
	}
	if tag != "" {
		if !strings.Contains(strings.ToLower(node.FullID), strings.ToLower(tag)) {
			return false
		}
	}
	return true
}

func formatOOBInteraction(node oobInteractionNode, bodyLimit int) OOBInteractionSummary {
	rawReq := node.RawRequest
	rawResp := ""
	if node.RawResponse != nil {
		rawResp = *node.RawResponse
	}
	if node.Protocol == "HTTP" || node.Protocol == "HTTPS" {
		rawReq = httputil.RedactRawHeaders(rawReq)
		rawResp = httputil.RedactRawHeaders(rawResp)
	}

	rawReq, reqTrunc := truncateOOBText(rawReq, bodyLimit)
	rawResp, respTrunc := truncateOOBText(rawResp, bodyLimit)

	out := OOBInteractionSummary{
		ID:            node.ID,
		FullID:        node.FullID,
		MatchedTag:    extractCanaryTag(node.FullID),
		Protocol:      node.Protocol,
		RemoteAddress: node.RemoteAddress,
		Timestamp:     node.Timestamp,
		CreatedAt:     time.UnixMilli(node.Timestamp).UTC().Format(time.RFC3339),
		RawRequest:    rawReq,
		RawResponse:   rawResp,
		Truncated:     reqTrunc || respTrunc,
	}
	if node.Metadata != nil {
		if node.Metadata.QueryType != "" {
			out.DNSQueryType = node.Metadata.QueryType
		}
		if node.Metadata.From != "" {
			out.SMTPFrom = node.Metadata.From
		}
	}
	return out
}

func truncateOOBText(s string, limit int) (string, bool) {
	if limit <= 0 || len(s) <= limit {
		return s, false
	}
	end := httputil.RuneBoundary([]byte(s), limit)
	return s[:end], end < len(s)
}

func extractCanaryTag(fullID string) string {
	for label := range strings.SplitSeq(fullID, ".") {
		if len(label) > 5 && label[len(label)-5] == '-' && isHex4(label[len(label)-4:]) {
			return label[:len(label)-5]
		}
	}
	return ""
}

func isHex4(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func resolveSubscriptionToken(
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
	token, _ := auth.StaticToken()
	return token, nil
}

func collectSubscriptionEvents(
	ctx context.Context,
	waitCtx context.Context,
	sub *gqlsub.Subscription,
	handle func(json.RawMessage) (bool, error),
) (bool, error) {
	for {
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			return true, nil

		case ev, ok := <-sub.Events():
			if !ok {
				if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
					return true, nil
				}
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				return false, fmt.Errorf("subscription closed unexpectedly")
			}
			if ev.Err != nil {
				if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
					return true, nil
				}
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				return false, ev.Err
			}
			done, err := handle(ev.Data)
			if err != nil {
				return false, err
			}
			if done {
				return false, nil
			}
		}
	}
}
