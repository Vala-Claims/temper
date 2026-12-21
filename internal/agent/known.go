package agent

import (
	"fmt"
	"strings"

	"github.com/Vala-Claims/temper/internal/config"
)

// Known IDs and aliases. Values are adapter types.
var Known = map[string]string{
	"native":      "temper",
	"temper":      "temper",
	"hermes":      "hermes",
	"opencode":    "opencode",
	"muse":        "muse",
	"muse-code":   "muse",
	"claude":      "claude-code",
	"claude-code": "claude-code",
	"codex":       "codex",
	"goose":       "goose",
	"cursor":      "cursor",
	"omp":         "omp",
}

func Normalize(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func IsKnown(id string) bool {
	_, ok := Known[Normalize(id)]
	return ok
}

func TypeOf(id string) string {
	if t, ok := Known[Normalize(id)]; ok {
		return t
	}
	return ""
}

func Implemented(id string) bool {
	switch TypeOf(id) {
	case "temper", "hermes", "cursor", "opencode", "muse", "goose", "claude-code", "codex", "omp":
		return true
	default:
		return false
	}
}

func IsNative(id string) bool {
	return TypeOf(id) == "temper" || Normalize(id) == "" || Normalize(id) == "native"
}

// ExecSpec returns the configured generic-exec spec for id, if any.
func ExecSpec(id string, cfg config.Config) (config.Agent, bool) {
	id = Normalize(id)
	if id == "" || cfg.Agents == nil {
		return config.Agent{}, false
	}
	a, ok := cfg.Agents[id]
	if !ok || !strings.EqualFold(strings.TrimSpace(a.Type), "exec") {
		return config.Agent{}, false
	}
	return a, true
}

// IsExec reports whether id names a configured generic-exec agent.
func IsExec(id string, cfg config.Config) bool {
	_, ok := ExecSpec(id, cfg)
	return ok
}

// ImplementedCfg extends Implemented with configured generic-exec agents.
func ImplementedCfg(id string, cfg config.Config) bool {
	return Implemented(id) || IsExec(id, cfg)
}

// IsExternalCfg extends IsExternal with configured generic-exec agents.
func IsExternalCfg(id string, cfg config.Config) bool {
	return IsExternal(id) || IsExec(id, cfg)
}

func IsExternal(id string) bool {
	id = Normalize(id)
	if id == "" || IsNative(id) {
		return false
	}
	return IsKnown(id)
}

// Resolve looks up a first-token or configured agent id.
func Resolve(id string, cfg config.Config) (name, typ string, ok bool) {
	id = Normalize(id)
	if id == "" {
		return "", "", false
	}
	if t, found := Known[id]; found {
		return id, t, true
	}
	if cfg.Agents != nil {
		if a, found := cfg.Agents[id]; found && a.Type != "" {
			return id, a.Type, true
		}
	}
	return "", "", false
}

func UnimplementedError(id string) error {
	return fmt.Errorf("%s adapter is not wired yet", Normalize(id))
}
