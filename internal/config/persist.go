package config

import (
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

func ProjectConfigFile(files []string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	want := map[string]bool{
		canon(filepath.Join(cwd, "temper.yaml")):            true,
		canon(filepath.Join(cwd, ".temper", "config.yaml")): true,
	}
	for _, f := range files {
		if want[canon(f)] {
			abs, err := filepath.Abs(f)
			if err != nil {
				return f
			}
			return abs
		}
	}
	return ""
}

func PersistReflexMode(path, mode string) error {
	if path == "" {
		return nil
	}
	mode = Reflex{Mode: mode}.EffectiveMode()
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var overlay map[string]any
	if err := yaml.Unmarshal(raw, &overlay); err != nil {
		return err
	}
	if overlay == nil {
		overlay = map[string]any{}
	}
	reflex, _ := overlay["reflex"].(map[string]any)
	if reflex == nil {
		reflex = map[string]any{}
	}
	reflex["mode"] = mode
	overlay["reflex"] = reflex
	out, err := yaml.Marshal(overlay)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

func NormalizeReflexMode(mode string) string {
	return Reflex{Mode: strings.TrimSpace(mode)}.EffectiveMode()
}

// PersistDecider writes or removes the optional vcto.decider entry in the
// named config file, using the same read-modify-write YAML overlay as
// PersistReflexMode. A nil entry removes the key (and the vcto section when
// it becomes empty); the caller verifies the result by re-reading, because
// a write that cannot be read back is not a completed write.
func PersistDecider(path string, entry *VCTODecider) error {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var overlay map[string]any
	if err := yaml.Unmarshal(raw, &overlay); err != nil {
		return err
	}
	if overlay == nil {
		overlay = map[string]any{}
	}
	vcto, _ := overlay["vcto"].(map[string]any)
	if vcto == nil {
		vcto = map[string]any{}
	}
	if entry == nil {
		delete(vcto, "decider")
	} else {
		decider := map[string]any{"kind": entry.Kind, "url": entry.URL}
		if entry.Checkpoint != "" {
			decider["checkpoint"] = entry.Checkpoint
		}
		vcto["decider"] = decider
	}
	if len(vcto) == 0 {
		delete(overlay, "vcto")
	} else {
		overlay["vcto"] = vcto
	}
	out, err := yaml.Marshal(overlay)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// EnsureConfigFile creates parent directories and an empty YAML document when
// path is set but the file is absent. Used when the operator pins --config.
func EnsureConfigFile(path string) error {
	if path == "" {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("{}\n"), 0o644)
}

func canon(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}
