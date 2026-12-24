package sandbox

import (
	"os"
	"regexp"
	"strings"
)

var (
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`),
		regexp.MustCompile(`ghp_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
		regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._-]{16,}`),
		regexp.MustCompile(`(?i)(api_key|apikey|secret|password|token)\s*[:=]\s*["']?[A-Za-z0-9._/-]{8,}["']?`),
	}

	sensitiveEnvKeys = []string{
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY",
		"GEMINI_API_KEY",
		"GITHUB_TOKEN",
		"GH_TOKEN",
		"AWS_SECRET_ACCESS_KEY",
		"AWS_SESSION_TOKEN",
		"DATABASE_URL",
	}
)

// Redactor scrubs secrets, tokens, and sensitive environment variable values from strings.
type Redactor struct {
	envValues []string
}

// NewRedactor creates a Redactor seeded with current sensitive environment variable values
// plus any extra literal secrets provided by the caller.
func NewRedactor(extraSecrets ...string) *Redactor {
	var vals []string
	for _, key := range sensitiveEnvKeys {
		if v := strings.TrimSpace(os.Getenv(key)); len(v) >= 6 {
			vals = append(vals, v)
		}
	}
	for _, s := range extraSecrets {
		if s = strings.TrimSpace(s); len(s) >= 6 {
			vals = append(vals, s)
		}
	}
	return &Redactor{envValues: vals}
}

// Redact replaces any detected secrets or sensitive env values with [REDACTED].
func (r *Redactor) Redact(input string) string {
	out := input
	for _, val := range r.envValues {
		out = strings.ReplaceAll(out, val, "[REDACTED]")
	}
	for _, re := range secretPatterns {
		out = re.ReplaceAllStringFunc(out, func(match string) string {
			if strings.Contains(match, "=") {
				parts := strings.SplitN(match, "=", 2)
				return parts[0] + "=[REDACTED]"
			}
			if strings.Contains(match, ":") {
				parts := strings.SplitN(match, ":", 2)
				return parts[0] + ": [REDACTED]"
			}
			if strings.HasPrefix(strings.ToLower(match), "bearer ") {
				return "Bearer [REDACTED]"
			}
			return "[REDACTED]"
		})
	}
	return out
}

// SanitizedEnv returns a copy of os.Environ() with sensitive keys stripped.
func SanitizedEnv() []string {
	blocked := make(map[string]bool, len(sensitiveEnvKeys))
	for _, k := range sensitiveEnvKeys {
		blocked[k] = true
	}
	var clean []string
	for _, entry := range os.Environ() {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if blocked[strings.ToUpper(k)] {
			continue
		}
		clean = append(clean, entry)
	}
	return clean
}
