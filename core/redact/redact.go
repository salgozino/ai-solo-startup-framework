// Package redact masks credentials in text the framework stores for humans to read (turn
// transcripts). It is a safety net, not a guarantee: it replaces the exact secret values it
// was given and anything shaped like a well-known credential.
package redact

import (
	"regexp"
	"sort"
	"strings"
)

// Mask replaces what was redacted.
const Mask = "<REDACTED>"

// secretName matches environment variable names that usually hold a credential.
// PWD and OLDPWD (directories) and *_SOCK (socket paths, e.g. SSH_AUTH_SOCK) are not
// secrets: masking them blanked every path under the working directory in transcripts.
var secretName = regexp.MustCompile(`(?i)(token|secret|passw(or)?d|_pwd$|api_?key|access_?key|private_?key|credential|auth)`)
var notSecret = regexp.MustCompile(`(?i)^(old)?pwd$|_sock$`)

type rule struct {
	re   *regexp.Regexp
	repl string
}

var rules = []rule{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`), Mask},
	{regexp.MustCompile(`(://)[^/\s:@]+:[^/\s@]+@`), "${1}" + Mask + "@"},
	{regexp.MustCompile(`\d{8,10}:[A-Za-z0-9_-]{35}\b`), Mask},                                    // Telegram bot token
	{regexp.MustCompile(`\b(sk|pk|rk)-[A-Za-z0-9_-]{16,}`), Mask},                                 // OpenAI / Anthropic style keys
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}\b|\bgithub_pat_[A-Za-z0-9_]{30,}`), Mask},   // GitHub
	{regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`), Mask},                                 // Slack
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), Mask},                                            // AWS access key id
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`), Mask}, // JWT
	{regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{12,}`), "${1}" + Mask},
	{regexp.MustCompile(`(?i)\b([A-Za-z0-9_]*(?:password|passwd|token|secret|api[_-]?key|access[_-]?key)["']?\s*[:=]\s*["']?)[^\s"'&,;]{6,}`), "${1}" + Mask},
}

// Redactor masks a fixed set of secret values plus credential-shaped strings.
type Redactor struct{ exact []string }

// New returns a redactor for the given secret values. Values shorter than 8 characters
// are ignored: masking them would mangle ordinary text.
func New(secrets ...string) *Redactor {
	seen := map[string]bool{}
	var exact []string
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if len(s) >= 8 && !seen[s] {
			seen[s] = true
			exact = append(exact, s)
		}
	}
	// longest first, so a secret that contains another is masked whole
	sort.Slice(exact, func(i, j int) bool { return len(exact[i]) > len(exact[j]) })
	return &Redactor{exact: exact}
}

// FromEnv returns the values of the variables in environ (KEY=VALUE) whose name looks like
// it holds a credential.
func FromEnv(environ []string) []string {
	var out []string
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && secretName.MatchString(k) && !notSecret.MatchString(k) {
			out = append(out, v)
		}
	}
	return out
}

// Redact returns s with every known secret and credential-shaped string masked.
func (r *Redactor) Redact(s string) string {
	if s == "" {
		return s
	}
	if r != nil {
		for _, v := range r.exact {
			s = strings.ReplaceAll(s, v, Mask)
		}
	}
	for _, rl := range rules {
		s = rl.re.ReplaceAllString(s, rl.repl)
	}
	return s
}
