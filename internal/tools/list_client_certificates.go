package tools

import (
	"context"
	"fmt"

	gql "github.com/Khan/genqlient/graphql"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const listClientCertificatesQuery = `query ListClientCertificates {
  clientCertificates {
    id
    enabled
    rank
    allowlist
    denylist
    metadata {
      fingerprint { algorithm digest }
      subject { commonName country organization organizationalUnit }
      issuer { commonName country organization organizationalUnit }
      validity { notBefore notAfter }
    }
  }
}`

type gqlCertificateSubject struct {
	CommonName         string `json:"commonName"`
	Country            string `json:"country"`
	Organization       string `json:"organization"`
	OrganizationalUnit string `json:"organizationalUnit"`
}

type listClientCertificatesResp struct {
	ClientCertificates []struct {
		ID        string   `json:"id"`
		Enabled   bool     `json:"enabled"`
		Rank      string   `json:"rank"`
		Allowlist []string `json:"allowlist"`
		Denylist  []string `json:"denylist"`
		Metadata  struct {
			Fingerprint struct {
				Algorithm string `json:"algorithm"`
				Digest    string `json:"digest"`
			} `json:"fingerprint"`
			Subject  gqlCertificateSubject `json:"subject"`
			Issuer   gqlCertificateSubject `json:"issuer"`
			Validity struct {
				NotBefore string `json:"notBefore"`
				NotAfter  string `json:"notAfter"`
			} `json:"validity"`
		} `json:"metadata"`
	} `json:"clientCertificates"`
}

// ListClientCertificatesInput is the input for caido_list_client_certificates.
type ListClientCertificatesInput struct{}

// ClientCertificateSubject holds X.509 subject or issuer attributes.
type ClientCertificateSubject struct {
	CommonName         string `json:"commonName"`
	Country            string `json:"country"`
	Organization       string `json:"organization"`
	OrganizationalUnit string `json:"organizationalUnit"`
}

// ClientCertificateFingerprint holds a certificate fingerprint algorithm and digest.
type ClientCertificateFingerprint struct {
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
}

// ClientCertificateSummary is the read-only metadata summary of one client certificate.
type ClientCertificateSummary struct {
	ID          string                       `json:"id"`
	Enabled     bool                         `json:"enabled"`
	Rank        string                       `json:"rank"`
	Allowlist   []string                     `json:"allowlist"`
	Denylist    []string                     `json:"denylist"`
	Subject     ClientCertificateSubject     `json:"subject"`
	Issuer      ClientCertificateSubject     `json:"issuer"`
	NotBefore   string                       `json:"notBefore"`
	NotAfter    string                       `json:"notAfter"`
	Fingerprint ClientCertificateFingerprint `json:"fingerprint"`
}

// ListClientCertificatesOutput is the output of caido_list_client_certificates.
type ListClientCertificatesOutput struct {
	Certificates []ClientCertificateSummary `json:"certificates"`
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func toCertificateSubject(s gqlCertificateSubject) ClientCertificateSubject {
	return ClientCertificateSubject(s)
}

func listClientCertificatesHandler(
	client *caido.Client,
) func(context.Context, *mcp.CallToolRequest, ListClientCertificatesInput) (*mcp.CallToolResult, ListClientCertificatesOutput, error) {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		input ListClientCertificatesInput,
	) (*mcp.CallToolResult, ListClientCertificatesOutput, error) {
		var data listClientCertificatesResp
		if err := client.GraphQL.MakeRequest(ctx, &gql.Request{
			OpName: "ListClientCertificates",
			Query:  listClientCertificatesQuery,
		}, &gql.Response{Data: &data}); err != nil {
			return nil, ListClientCertificatesOutput{}, fmt.Errorf("list client certificates: %w", err)
		}

		certs := make([]ClientCertificateSummary, 0, len(data.ClientCertificates))
		for _, c := range data.ClientCertificates {
			certs = append(certs, ClientCertificateSummary{
				ID:        c.ID,
				Enabled:   c.Enabled,
				Rank:      c.Rank,
				Allowlist: nonNilStrings(c.Allowlist),
				Denylist:  nonNilStrings(c.Denylist),
				Subject:   toCertificateSubject(c.Metadata.Subject),
				Issuer:    toCertificateSubject(c.Metadata.Issuer),
				NotBefore: c.Metadata.Validity.NotBefore,
				NotAfter:  c.Metadata.Validity.NotAfter,
				Fingerprint: ClientCertificateFingerprint{
					Algorithm: c.Metadata.Fingerprint.Algorithm,
					Digest:    c.Metadata.Fingerprint.Digest,
				},
			})
		}

		return nil, ListClientCertificatesOutput{Certificates: certs}, nil
	}
}

// RegisterListClientCertificatesTool registers the caido_list_client_certificates tool.
func RegisterListClientCertificatesTool(server *mcp.Server, client *caido.Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "caido_list_client_certificates",
		Title:       "List Client Certificates",
		Description: `List configured mTLS client certificates (read-only metadata: subject, issuer, validity, fingerprint, allowlist/denylist).`,
		InputSchema: map[string]any{"type": "object"},
		Annotations: readOnlyAnn(),
	}, listClientCertificatesHandler(client))
}
