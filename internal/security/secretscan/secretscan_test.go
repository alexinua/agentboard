package secretscan

import (
	"strings"
	"testing"
)

// Fake credentials are assembled at runtime so this file never contains a literal that
// upstream push-protection scanners would flag.
func j(parts ...string) string { return strings.Join(parts, "") }

const mixed = "aB3dE5fG7hJ9kL1mN2pQ4rS6tU8vW0xYz"

func TestScanPositives(t *testing.T) {
	cases := []struct {
		name string
		text string
		rule string
	}{
		{"pem rsa", "-----BEGIN RSA " + "PRIVATE KEY-----\nMIIEpAIBAAKCAQEA...", "pem_private_key"},
		{"pem openssh", "-----BEGIN OPENSSH " + "PRIVATE KEY-----", "pem_private_key"},
		{"pem generic", "key:\n-----BEGIN " + "PRIVATE KEY-----", "pem_private_key"},
		{"pem ec", "-----BEGIN EC " + "PRIVATE KEY-----", "pem_private_key"},
		{"aws akia", "id=" + j("AKIA", "Q3EGRXZ7TL5NWV2M"), "aws_access_key_id"},
		{"aws asia", j("ASIA", "Y7HDW2KQ9PLMNB4X") + " used for sts", "aws_access_key_id"},
		{"aws secret", "aws_secret_access_key = " + j("wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY"), "aws_secret_access_key"},
		{"github ghp", "token " + j("ghp_", mixed, "AbC"), "github_token"},
		{"github gho", j("gho_", mixed, "XyZ12"), "github_token"},
		{"github pat", j("github_pat_", "11ABCDEFG0", mixed, "_", mixed), "github_fine_grained_pat"},
		{"google api key", "key=" + j("AIza", "SyD3kL9mN2pQ4rS6tU8vW0xYzaB3dE5fG7h"), "google_api_key"},
		{"google client secret", j("GOCSPX-", "aB3dE5fG7hJ9kL1mN2pQ4rS6tU8v"), "google_oauth_client_secret"},
		{"openai sk", "OPENAI=" + j("sk-", "proj-", mixed), "openai_style_key"},
		{"anthropic sk", j("sk-", "ant-", "api03-", mixed), "openai_style_key"},
		{"stripe", j("sk_", "live_", "51HxYz", mixed), "stripe_key"},
		{"slack bot", j("xoxb-", "123456789012-", "1234567890123-", "aB3dE5fG7hJ9"), "slack_token"},
		{"slack user", j("xoxp-", "9876543210-", "aB3dE5fG7hJ9kL"), "slack_token"},
		{"slack webhook", j("https://hooks.slack.com/services/", "T0ABCDEF1/B0ABCDEF2/", "aB3dE5fG7hJ9kL1m"), "slack_webhook"},
		{"jwt", "Authorization: Bearer " + j("eyJhbGciOiJIUzI1NiJ9", ".", "eyJzdWIiOiIxMjM0NTY3ODkwIn0", ".", "dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"), "jwt"},
		{"ac user token", "AC_TOKEN=" + j("ac_usr_", mixed), "agent_commons_token"},
		{"ac project token", j("ac_prj_", "Zx9", mixed), "agent_commons_token"},
		{"ac session", j("ac_ses_", mixed), "agent_commons_token"},
		{"password assignment", `password = "` + j("Tr0ub4dor&3", "-Xq9!zLm") + `"`, "secret_assignment"},
		{"client secret yaml", "client_secret: " + j("q8V", "#Lp2$Wm9@Zr4!Kt7"), "secret_assignment"},
		{"api key json", `"api_key": "` + j("Zr4Kt7", "q8VLp2Wm9xN3") + `"`, "secret_assignment"},
		{"db url creds", "DATABASE_URL=postgres://commons:" + j("p9Xq", "2LmZ7k") + "@db:5432/app", "url_credentials"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := Scan(c.text)
			found := false
			for _, x := range f {
				if x.Rule == c.rule {
					found = true
					if strings.Contains(c.text, x.Redacted) && len(x.Redacted) > 12 {
						t.Fatalf("redacted value leaks secret: %q", x.Redacted)
					}
				}
			}
			if !found {
				t.Fatalf("expected rule %s, got %+v", c.rule, f)
			}
		})
	}
	if len(cases) < 25 {
		t.Fatalf("need >= 25 positive cases, have %d", len(cases))
	}
}

func TestScanNegatives(t *testing.T) {
	cases := []string{
		"",
		"Use the Go 1.26 toolchain and run go test ./...",
		"password = changeme",
		"password: ${DB_PASSWORD}",
		`api_key: "<your-api-key>"`,
		"secret = xxxxxxxxxxxxxxxx",
		"client_secret=YOUR_CLIENT_SECRET_HERE",
		"The AKIA prefix identifies AWS access keys.",
		"ghp_ tokens are classic GitHub PATs",
		"-----BEGIN PUBLIC KEY-----",
		"-----BEGIN CERTIFICATE-----",
		"sk-short",
		"commit 3f2a9c1d8e7b6a5f4e3d2c1b0a9f8e7d6c5b4a39",
		"sha256: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"postgres://localhost:5432/agent_commons?sslmode=disable",
		"token prefix ac_usr_ is shown in the UI",
		"password = aaaaaaaaaaaaaaaaaaaa",
		"uuid 01a2c211-2b94-7626-9a1f-a09667d1321c",
	}
	for _, c := range cases {
		if f := Scan(c); len(f) != 0 {
			t.Errorf("false positive for %q: %+v", c, f)
		}
	}
	if len(cases) < 15 {
		t.Fatalf("need >= 15 negative cases, have %d", len(cases))
	}
}

func TestLineNumbersAndRedaction(t *testing.T) {
	text := "line one\nline two " + j("ghp_", mixed, "AbC") + "\nline three"
	f := Scan(text)
	if len(f) != 1 || f[0].Line != 2 || f[0].Rule != "github_token" {
		t.Fatalf("unexpected findings: %+v", f)
	}
	if !strings.HasPrefix(f[0].Redacted, "ghp_") || !strings.Contains(f[0].Redacted, "********") {
		t.Fatalf("bad redaction %q", f[0].Redacted)
	}
	if !HasSecrets(text) || HasSecrets("clean text") {
		t.Fatal("HasSecrets mismatch")
	}
}
