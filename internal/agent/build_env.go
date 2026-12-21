package agent

import "os"

// buildEnvKeys is the shared environment allowlist every foreground build
// resolver forwards to its CLI. It is deliberately a fixed list (never a
// full os.Environ pass) so launches stay deterministic and no unexpected
// override reaches an agent — but it must cover what CLIs need to resolve
// their logged-in identity and sandbox paths.
//
// USER belongs here: Claude Code resolves its subscription credential from
// the logged-in user identity, and without USER `claude auth status`
// reports loggedIn:false — dispatch rejects a working login. (Found by the
// VCTO full-cycle pilot; the list was previously duplicated per adapter and
// drifted.)
func buildEnvKeys(extra ...string) []string {
	keys := []string{
		"HOME",
		"USER",
		"USERPROFILE",
		"PATH",
		"TMPDIR",
		"TEMP",
		"TMP",
		"LANG",
		"LC_ALL",
		"SystemRoot",
	}
	return append(keys, extra...)
}

// buildEnv renders the allowlisted environment from the current process
// environment. Keys that are unset are skipped.
func buildEnv(extra ...string) []string {
	var out []string
	for _, key := range buildEnvKeys(extra...) {
		if value, ok := os.LookupEnv(key); ok {
			out = append(out, key+"="+value)
		}
	}
	return out
}
