package tools_test

import (
	"testing"

	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/testutil"
	"github.com/c0tton-fluff/caido-mcp-server/v4/internal/tools"
	caido "github.com/caido-community/sdk-go"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestListClientCertificatesTool(t *testing.T) {
	t.Run("lists client certificates with metadata and normalizes nil lists", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterListClientCertificatesTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("ListClientCertificates", map[string]any{
			"clientCertificates": []map[string]any{
				{
					"id":        "cert-1",
					"enabled":   true,
					"rank":      "0|hzzzzz:",
					"allowlist": []string{"*.internal.example"},
					"denylist":  nil,
					"metadata": map[string]any{
						"fingerprint": map[string]any{
							"algorithm": "SHA256",
							"digest":    "ab:cd:ef",
						},
						"subject": map[string]any{
							"commonName":         "scanner-client",
							"country":            "US",
							"organization":       "Acme",
							"organizationalUnit": "Sec",
						},
						"issuer": map[string]any{
							"commonName":         "Acme Root CA",
							"country":            "US",
							"organization":       "Acme",
							"organizationalUnit": "PKI",
						},
						"validity": map[string]any{
							"notBefore": "2026-01-01T00:00:00Z",
							"notAfter":  "2027-01-01T00:00:00Z",
						},
					},
				},
			},
		})

		res := env.CallTool(t, "caido_list_client_certificates", map[string]any{})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}

		out := testutil.UnmarshalToolResult[tools.ListClientCertificatesOutput](t, res)
		if len(out.Certificates) != 1 {
			t.Fatalf("got %d certificates, want 1", len(out.Certificates))
		}
		c := out.Certificates[0]
		if c.ID != "cert-1" || !c.Enabled || c.Rank != "0|hzzzzz:" {
			t.Fatalf("unexpected cert summary: %+v", c)
		}
		if len(c.Allowlist) != 1 || c.Allowlist[0] != "*.internal.example" {
			t.Fatalf("unexpected allowlist: %v", c.Allowlist)
		}
		if c.Denylist == nil || len(c.Denylist) != 0 {
			t.Fatalf("expected non-nil empty denylist, got %#v", c.Denylist)
		}
		if c.Subject.CommonName != "scanner-client" || c.Issuer.CommonName != "Acme Root CA" {
			t.Fatalf("unexpected subject/issuer: %+v / %+v", c.Subject, c.Issuer)
		}
		if c.NotBefore != "2026-01-01T00:00:00Z" || c.NotAfter != "2027-01-01T00:00:00Z" {
			t.Fatalf("unexpected validity: %s .. %s", c.NotBefore, c.NotAfter)
		}
		if c.Fingerprint.Algorithm != "SHA256" || c.Fingerprint.Digest != "ab:cd:ef" {
			t.Fatalf("unexpected fingerprint: %+v", c.Fingerprint)
		}
	})

	t.Run("empty list", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterListClientCertificatesTool(s, c)
		})
		env.Mock.ValidateAgainstSchema()
		env.Mock.On("ListClientCertificates", map[string]any{
			"clientCertificates": []map[string]any{},
		})

		res := env.CallTool(t, "caido_list_client_certificates", map[string]any{})
		if res.IsError {
			t.Fatalf("unexpected error: %s", contentText(res))
		}
		out := testutil.UnmarshalToolResult[tools.ListClientCertificatesOutput](t, res)
		if out.Certificates == nil || len(out.Certificates) != 0 {
			t.Fatalf("expected empty non-nil certificates, got %#v", out.Certificates)
		}
	})

	t.Run("graphql error surfaces", func(t *testing.T) {
		env := testutil.NewMCPTestEnv(t, func(s *mcp.Server, c *caido.Client) {
			tools.RegisterListClientCertificatesTool(s, c)
		})
		res := env.CallTool(t, "caido_list_client_certificates", map[string]any{})
		if !res.IsError {
			t.Fatal("expected error when unmocked")
		}
	})
}
