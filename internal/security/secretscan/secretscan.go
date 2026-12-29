// Package secretscan detects credentials and private keys in text before it is shared
// beyond its author (skills, commons promotion). It is dependency-free and conservative:
// a finding is reported only for well-known token formats or for high-entropy values
// assigned to secret-looking names.
package secretscan

import (
	"math"
	"regexp"
	"strings"
)

// Finding describes one detected secret. Redacted never contains the full secret.
type Finding struct {
	Rule     string `json:"rule"`
	Line     int    `json:"line"`
	Redacted string `json:"redacted"`
}

type rule struct {
	name string
	re   *regexp.Regexp
	// group selects the capture group that holds the secret (0 = whole match).
	group int
	// minEntropy > 0 additionally requires Shannon entropy (bits/char) of the secret.
	minEntropy float64
}

var rules = []rule{
	{name: "pem_private_key", re: regexp.MustCompile(`-----BEGIN (?:RSA |EC |DSA |OPENSSH |ENCRYPTED |PGP )?PRIVATE KEY(?: BLOCK)?-----`)},
	{name: "aws_access_key_id", re: regexp.MustCompile(`\b((?:AKIA|ASIA|AGPA|AIDA|AROA|ANPA|ANVA|AIPA)[0-9A-Z]{16})\b`), group: 1},
	{name: "aws_secret_access_key", re: regexp.MustCompile(`(?i)aws_?secret_?(?:access_?)?key["']?\s*[:=]\s*["']?([A-Za-z0-9/+=]{40})(?:[^A-Za-z0-9/+=]|$)`), group: 1},
	{name: "github_token", re: regexp.MustCompile(`\b((?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,255})\b`), group: 1},
	{name: "github_fine_grained_pat", re: regexp.MustCompile(`\b(github_pat_[A-Za-z0-9_]{50,255})\b`), group: 1},
	{name: "google_api_key", re: regexp.MustCompile(`\b(AIza[0-9A-Za-z_\-]{35})\b`), group: 1},
	{name: "google_oauth_client_secret", re: regexp.MustCompile(`\b(GOCSPX-[0-9A-Za-z_\-]{28})\b`), group: 1},
	{name: "openai_style_key", re: regexp.MustCompile(`\b(sk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_\-]{20,})\b`), group: 1, minEntropy: 3.0},
	{name: "stripe_key", re: regexp.MustCompile(`\b((?:sk|rk)_(?:live|test)_[0-9A-Za-z]{20,})\b`), group: 1},
	{name: "slack_token", re: regexp.MustCompile(`\b(xox[abposr]-[0-9A-Za-z\-]{10,})\b`), group: 1},
	{name: "slack_webhook", re: regexp.MustCompile(`(https://hooks\.slack\.com/services/T[0-9A-Z]+/B[0-9A-Z]+/[0-9A-Za-z]+)`), group: 1},
	{name: "jwt", re: regexp.MustCompile(`\b(eyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,})\b`), group: 1},
	{name: "agent_commons_token", re: regexp.MustCompile(`\b(ac_(?:usr|prj|tsk|ses|tg)_[A-Za-z0-9_\-]{16,})\b`), group: 1},
	{name: "url_credentials", re: regexp.MustCompile(`\b[a-z][a-z0-9+.\-]*://[^\s/:@]+:([^\s/@]{6,})@[^\s/]+`), group: 1, minEntropy: 2.5},
	{
		name:       "secret_assignment",
		re:         regexp.MustCompile(`(?i)\b(?:password|passwd|pwd|secret|client_secret|api_?key|access_?token|auth_?token|private_?key)["']?\s*[:=]\s*["']?([^\s"'<>]{12,})`),
		group:      1,
		minEntropy: 3.5,
	},
}

// placeholder values that are obviously not real secrets.
var placeholderRe = regexp.MustCompile(`(?i)^(?:x{4,}|\*{4,}|<[^>]+>|\$\{?[A-Z0-9_]+\}?|your[_\-]?.*|example.*|changeme.*|placeholder.*|redacted.*|dummy.*|test[_\-]?(?:key|secret|token).*|\.\.\.+)$`)

// Scan returns all findings in text (empty slice when clean).
func Scan(text string) []Finding {
	out := make([]Finding, 0)
	if text == "" {
		return out
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		for _, r := range rules {
			for _, m := range r.re.FindAllStringSubmatch(line, -1) {
				secret := m[0]
				if r.group > 0 && r.group < len(m) {
					secret = m[r.group]
				}
				if r.name != "pem_private_key" && placeholderRe.MatchString(strings.Trim(secret, `"',;`)) {
					continue
				}
				if r.minEntropy > 0 && shannonEntropy(secret) < r.minEntropy {
					continue
				}
				out = append(out, Finding{Rule: r.name, Line: i + 1, Redacted: redact(secret)})
			}
		}
	}
	return out
}

// HasSecrets is a convenience wrapper.
func HasSecrets(text string) bool { return len(Scan(text)) > 0 }

func redact(s string) string {
	if len(s) <= 8 {
		return strings.Repeat("*", len(s))
	}
	return s[:4] + strings.Repeat("*", 8) + s[len(s)-2:]
}

func shannonEntropy(s string) float64 {
	if s == "" {
		return 0
	}
	freq := make(map[rune]float64)
	n := 0.0
	for _, c := range s {
		freq[c]++
		n++
	}
	h := 0.0
	for _, f := range freq {
		p := f / n
		h -= p * math.Log2(p)
	}
	return h
}
