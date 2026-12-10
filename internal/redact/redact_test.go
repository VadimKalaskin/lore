package redact

import (
	"strings"
	"testing"
)

func TestText(t *testing.T) {
	r := New()
	cases := []struct {
		name, in   string
		wantTag    string // expected tag ("" = must stay unchanged)
		mustRemove string // substring that must disappear
	}{
		{"aws key", "id AKIAIOSFODNN7EXAMPLE here", "aws_access_key", "AKIAIOSFODNN7EXAMPLE"},
		{"openai key", "key sk-proj-abcdefghijklmnopqrstuvwx123", "api_key", "sk-proj-abcdefghijklmnopqrstuvwx123"},
		{"anthropic key", "sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAA", "api_key", "sk-ant-api03"},
		{"github token", "ghp_" + strings.Repeat("a", 36), "github_token", "ghp_"},
		{"github pat", "github_pat_" + strings.Repeat("b", 50), "github_token", "github_pat_"},
		{"gitlab token", "glpat-abcdefghij0123456789", "gitlab_token", "glpat-"},
		{"slack token", "xoxb-1234567890-abcdef", "slack_token", "xoxb-"},
		{"jwt", "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", "jwt", "eyJhbGciOiJIUzI1NiJ9"},
		{"pem", "-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----", "private_key", "MIIEow"},
		{"truncated pem", "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNz", "private_key", "b3BlbnNz"},
		{"env password", "DB_PASSWORD=hunter2secret", "secret_assignment", "hunter2secret"},
		{"yaml secret", "client_secret: \"s3cr3tValue9\"", "secret_assignment", "s3cr3tValue9"},
		{"stripe-like key var", "STRIPE_KEY=rk_live_51Habc", "secret_assignment", "rk_live_51Habc"},
		{"connection string", "postgres://lore:topsecret@db:5432/x", "connection_string", "topsecret"},
		{"redis url", "redis://default:p4ssw0rd@cache:6379", "connection_string", "p4ssw0rd"},
		{"json password", `{"password": "Qwerty!2024x"}`, "secret_assignment", "Qwerty!2024x"},
		{"bearer opaque", "curl -H 'Authorization: Bearer 8f14e45fceea167a5a36dedd4bea2543abcd'", "bearer_token", "8f14e45fceea167a5a36dedd4bea2543abcd"},
		{"google api key", "AIzaSyD-9tSrke72PouQMnMX-a7eZSW0jkFMBWY", "google_api_key", "AIzaSyD-9tSrke72PouQMnMX"},
		{"go mysql dsn", "dsn := \"app:Sup3rS3cret@tcp(127.0.0.1:3306)/db\"", "connection_string", "Sup3rS3cret"},
		// False positives that must be left alone.
		{"go short assignment", "token := cfg.Token()", "", ""},
		{"commit hash", "fixed in a94a8fe5ccb19ba61c4c0873d391e987982fbbd3", "", ""},
		{"uuid", "node 01a152b5-4af5-7530-bed9-26492b5f05c6 superseded", "", ""},
		{"russian prose", "Пароль от базы не храним в репозитории, токен берём из vault.", "", ""},
		{"bearer word", "the bearer of bad news", "", ""},
		{"email in url", "mailto:dev@example.com", "", ""},
		{"env reference", "DB_PASSWORD=${DB_PASSWORD}", "", ""},
		{"placeholder", "API_KEY=your_api_key_here", "", ""},
		{"prose mention", "Never read .env files or print TOKEN values.", "", ""},
		{"url without password", "https://git.example.com/general/acme-billing.git", "", ""},
		{"short value", "TOKEN=abc", "", ""},
		{"key name only", "the `secret_assignment` rule", "", ""},
		{"sk word", "risk-based skeleton sk-short", "", ""},
		{"jira key", "ACME-306 fix login", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, n := r.Text(c.in)
			if c.wantTag == "" {
				if got != c.in || n != 0 {
					t.Fatalf("false positive: %q -> %q", c.in, got)
				}
				return
			}
			if !strings.Contains(got, "[REDACTED:"+c.wantTag+"]") || n == 0 {
				t.Fatalf("%q -> %q, want tag %s", c.in, got, c.wantTag)
			}
			if c.mustRemove != "" && strings.Contains(got, c.mustRemove) {
				t.Fatalf("secret survived: %q", got)
			}
		})
	}
}

func TestKeepsVariableName(t *testing.T) {
	got, _ := New().Text("export GITLAB_TOKEN=abcdEFGH1234")
	if got != "export GITLAB_TOKEN=[REDACTED:secret_assignment]" {
		t.Fatalf("got %q", got)
	}
	got, _ = New().Text("postgres://lore:topsecret@db:5432/x")
	if got != "postgres://lore:[REDACTED:connection_string]@db:5432/x" {
		t.Fatalf("got %q", got)
	}
}

func TestDenied(t *testing.T) {
	deny := []string{".env*", "*sa.json", "*.pem", "*.key", "id_rsa*"}
	for _, p := range []string{"/x/.env", "/x/.env.local", "/x/fact-checking-sa.json", "/k/server.pem", "id_rsa.pub", "a/b.key"} {
		if !Denied(p, deny) {
			t.Errorf("%s must be denied", p)
		}
	}
	for _, p := range []string{"/x/CLAUDE.md", "/x/environment.md", "/x/sample.json", "keys.go"} {
		if Denied(p, deny) {
			t.Errorf("%s must be allowed", p)
		}
	}
}
