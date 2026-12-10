// Package redact removes secrets from text before it is stored or sent to an
// LLM. Matches are replaced with [REDACTED:<type>].
package redact

import (
	"path/filepath"
	"regexp"
	"strings"
)

type rule struct {
	name string
	re   *regexp.Regexp
	// group, when > 0, redacts only that capture group and keeps the rest
	// of the match (e.g. the variable name in KEY=VALUE).
	group int
}

// Redactor applies an ordered set of rules. It is safe for concurrent use.
type Redactor struct {
	rules []rule
}

// New returns a Redactor with the built-in rules.
func New() *Redactor {
	return &Redactor{rules: []rule{
		{name: "private_key", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`)},
		{name: "aws_access_key", re: regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA)[0-9A-Z]{16}\b`)},
		{name: "github_token", re: regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,}\b|\bgithub_pat_[A-Za-z0-9_]{40,}\b`)},
		{name: "gitlab_token", re: regexp.MustCompile(`\bglpat-[A-Za-z0-9_\-]{20,}\b`)},
		{name: "api_key", re: regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_\-]{20,}\b`)},
		{name: "slack_token", re: regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9\-]{10,}\b`)},
		{name: "google_api_key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}\b`)},
		{name: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\b`)},
		// scheme://user:password@host — keep scheme, user and host.
		{name: "connection_string", re: regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s:/@'"]+:([^\s@'"/]+)@`), group: 1},
		// Go/MySQL DSN user:password@tcp(host) — keep user and host.
		{name: "connection_string", re: regexp.MustCompile(`\b[A-Za-z0-9_.\-]+:([^\s@'"/:]+)@(?:tcp|unix)\(`), group: 1},
		// Authorization: Bearer <opaque token> (JWTs are caught above).
		{name: "bearer_token", re: regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9_\-.=+/]{20,})`), group: 1},
		// NAME=value / NAME: value where NAME mentions a secret. Values that
		// are references or placeholders are kept (see isPlaceholder).
		{name: "secret_assignment", re: regexp.MustCompile(
			`(?im)\b[A-Z0-9_.\-]*(?:PASSWORD|PASSWD|SECRET|TOKEN|API_?KEY|PRIVATE_?KEY|ACCESS_?KEY|_KEY)[A-Z0-9_]*\b["']?\s*[:=]\s*["']?([^\s"'#,;]+)`), group: 1},
	}}
}

// Text redacts s and returns the result and the number of replacements.
func (r *Redactor) Text(s string) (string, int) {
	total := 0
	for _, ru := range r.rules {
		s = replace(ru, s, &total)
	}
	return s, total
}

func replace(ru rule, s string, total *int) string {
	tag := "[REDACTED:" + ru.name + "]"
	if ru.group == 0 {
		return ru.re.ReplaceAllStringFunc(s, func(m string) string {
			*total++
			return tag
		})
	}
	var b strings.Builder
	last := 0
	for _, loc := range ru.re.FindAllStringSubmatchIndex(s, -1) {
		gs, ge := loc[2*ru.group], loc[2*ru.group+1]
		if gs < 0 || isPlaceholder(s[gs:ge]) {
			continue
		}
		b.WriteString(s[last:gs])
		b.WriteString(tag)
		last = ge
		*total++
	}
	b.WriteString(s[last:])
	return b.String()
}

// isPlaceholder reports values that are clearly not secrets: env references,
// template variables, already-redacted text, obvious placeholders and
// identifiers such as config-key names written in prose.
func isPlaceholder(v string) bool {
	v = strings.Trim(v, "`")
	if v == "" || len(v) < 4 {
		return true
	}
	lower := strings.ToLower(v)
	switch {
	case strings.HasPrefix(v, "$"), strings.HasPrefix(v, "${"), strings.HasPrefix(v, "{{"),
		strings.HasPrefix(v, "<"), strings.HasPrefix(v, "[REDACTED"), strings.HasPrefix(v, "%"),
		strings.HasPrefix(lower, "env("), strings.HasPrefix(lower, "process.env"), strings.HasPrefix(lower, "os.getenv"):
		return true
	}
	for _, p := range []string{"xxx", "***", "...", "changeme", "your_", "your-", "example", "placeholder", "null", "none", "true", "false"} {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

// Denied reports whether a file path matches a secrets denylist glob
// (matched against the base name, e.g. ".env*", "*sa.json").
func Denied(path string, denylist []string) bool {
	base := filepath.Base(path)
	for _, g := range denylist {
		if ok, _ := filepath.Match(g, base); ok {
			return true
		}
	}
	return false
}
