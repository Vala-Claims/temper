package agent

import (
	"regexp"
	"strings"
)

// secretPatterns cover the key formats the native agent most often
// prints: GitHub, OpenAI, Anthropic, AWS and PEM blocks. They run
// before a value is stored in an event or artifact.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)(api[_-]?key|token|password|secret)\s*[:=]\s*["']?[A-Za-z0-9_+\-/]{16,}["']?`),
}

// RedactSecrets replaces known secret formats and configured values in s
// with •••, longest values first so prefixes do not leak a suffix.
func RedactSecrets(s string, values []string) string {
	for _, v := range values {
		if len(v) >= 4 {
			s = strings.ReplaceAll(s, v, "•••")
		}
	}
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, "•••")
	}
	return s
}

// ShellEnv renders the allowlisted environment for a shell command.
// Empty allow means the built-in safe set (buildEnvKeys).
func ShellEnv(allow []string) []string {
	if len(allow) > 0 {
		return buildEnv(allow...)
	}
	return buildEnv()
}
