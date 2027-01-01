package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/provider"
)

type ToolFunc func(ctx context.Context, args json.RawMessage) (string, []string, error)

type Tool struct {
	Spec provider.ToolSpec
	Run  ToolFunc
}

// ShellPolicy is the native shell policy threaded into the tools.
type ShellPolicy struct {
	Policy   string
	Allow    []string
	Deny     []string
	EnvAllow []string
	Secrets  []string
	OnDecide func(command, decision string)
	// OnAsk gates an "ask" decision: return false to skip the command.
	// Nil means record and run, preserving unattended behaviour.
	OnAsk func(command string) bool
}

func NativeTools(root string, timeout time.Duration, pol ShellPolicy) []Tool {
	if timeout == 0 {
		timeout = 50 * time.Second
	}
	return []Tool{
		shellTool(root, timeout, pol),
		readTool(root, pol),
		writeTool(root, pol),
		patchTool(root, pol),
		searchTool(root, pol),
		gitTool(root, timeout, pol),
	}
}

func Specs(tools []Tool) []provider.ToolSpec {
	out := make([]provider.ToolSpec, len(tools))
	for i, t := range tools {
		out[i] = t.Spec
	}
	return out
}

func Lookup(tools []Tool, name string) (Tool, bool) {
	for _, t := range tools {
		if t.Spec.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

func schema(raw string) json.RawMessage { return json.RawMessage(raw) }

func shellTool(root string, timeout time.Duration, pol ShellPolicy) Tool {
	return Tool{
		Spec: provider.ToolSpec{
			Name:        "shell",
			Description: "Run a shell command in the workspace root.",
			Parameters:  schema(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`),
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, []string, error) {
			var in struct {
				Command string `json:"command"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return "", nil, err
			}
			decision := shellDecision(in.Command, pol)
			if pol.OnDecide != nil {
				pol.OnDecide(in.Command, decision)
			}
			if decision == "deny" {
				return "", nil, fmt.Errorf("command denied by shell policy")
			}
			if decision == "ask" && pol.OnAsk != nil && !pol.OnAsk(in.Command) {
				return "", nil, fmt.Errorf("command rejected at shell policy ask")
			}
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-c", in.Command)
			cmd.Dir = root
			cmd.Env = ShellEnv(pol.EnvAllow)
			var buf bytes.Buffer
			cmd.Stdout = &buf
			cmd.Stderr = &buf
			err := cmd.Run()
			out := RedactSecrets(buf.String(), pol.Secrets)
			if err != nil {
				return out, nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(out))
			}
			return out, nil, nil
		},
	}
}

func readTool(root string, pol ShellPolicy) Tool {
	return Tool{
		Spec: provider.ToolSpec{
			Name:        "read",
			Description: "Read a workspace file.",
			Parameters:  schema(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
		},
		Run: func(_ context.Context, args json.RawMessage) (string, []string, error) {
			var in struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return "", nil, err
			}
			p, err := confined(root, in.Path)
			if err != nil {
				return "", nil, err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return "", nil, err
			}
			if len(b) > 200_000 {
				b = append(b[:200_000], []byte("\n…truncated")...)
			}
			return RedactSecrets(string(b), pol.Secrets), nil, nil
		},
	}
}

func writeTool(root string, pol ShellPolicy) Tool {
	return Tool{
		Spec: provider.ToolSpec{
			Name:        "write",
			Description: "Write a workspace file. Creates parent dirs.",
			Parameters:  schema(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`),
		},
		Run: func(_ context.Context, args json.RawMessage) (string, []string, error) {
			var in struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return "", nil, err
			}
			p, err := confined(root, in.Path)
			if err != nil {
				return "", nil, err
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return "", nil, err
			}
			if err := os.WriteFile(p, []byte(in.Content), 0o644); err != nil {
				return "", nil, err
			}
			rel, _ := filepath.Rel(root, p)
			_ = RedactSecrets(in.Content, pol.Secrets)
			return "wrote " + rel, []string{rel}, nil
		},
	}
}

func patchTool(root string, pol ShellPolicy) Tool {
	return Tool{
		Spec: provider.ToolSpec{
			Name:        "patch",
			Description: "Apply a unified diff with git apply.",
			Parameters:  schema(`{"type":"object","properties":{"diff":{"type":"string"}},"required":["diff"]}`),
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, []string, error) {
			var in struct {
				Diff string `json:"diff"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return "", nil, err
			}
			for _, f := range diffPaths(in.Diff) {
				if _, err := confined(root, f); err != nil {
					return "", nil, fmt.Errorf("patch path escapes workspace: %s", f)
				}
			}
			cmd := exec.CommandContext(ctx, "git", "apply", "--whitespace=nowarn", "-")
			cmd.Dir = root
			cmd.Env = ShellEnv(pol.EnvAllow)
			cmd.Stdin = strings.NewReader(in.Diff)
			out, err := cmd.CombinedOutput()
			if err != nil {
				return RedactSecrets(string(out), pol.Secrets), nil, fmt.Errorf("patch: %w: %s", err, strings.TrimSpace(RedactSecrets(string(out), pol.Secrets)))
			}
			return "patched", changedFromDiff(in.Diff), nil
		},
	}
}

func searchTool(root string, pol ShellPolicy) Tool {
	return Tool{
		Spec: provider.ToolSpec{
			Name:        "search",
			Description: "Search workspace files for a regex/pattern.",
			Parameters:  schema(`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"}},"required":["pattern"]}`),
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, []string, error) {
			var in struct {
				Pattern string `json:"pattern"`
				Path    string `json:"path"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return "", nil, err
			}
			scope := root
			if in.Path != "" {
				p, err := confined(root, in.Path)
				if err != nil {
					return "", nil, err
				}
				scope = p
			}
			cmd := exec.CommandContext(ctx, "rg", "-n", "--hidden", "--glob", "!.git", "--glob", "!.temper", in.Pattern, scope)
			out, err := cmd.CombinedOutput()
			if err == nil {
				return RedactSecrets(string(out), pol.Secrets), nil, nil
			}
			cmd = exec.CommandContext(ctx, "grep", "-RIn", "--exclude-dir=.git", "--exclude-dir=.temper", in.Pattern, scope)
			out, err = cmd.CombinedOutput()
			if err != nil {
				if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
					return "", nil, nil
				}
				return RedactSecrets(string(out), pol.Secrets), nil, err
			}
			return RedactSecrets(string(out), pol.Secrets), nil, nil
		},
	}
}

func gitTool(root string, timeout time.Duration, pol ShellPolicy) Tool {
	return Tool{
		Spec: provider.ToolSpec{
			Name:        "git",
			Description: "Run a safe git subcommand: status, diff, log, add, commit, rev-parse.",
			Parameters:  schema(`{"type":"object","properties":{"args":{"type":"array","items":{"type":"string"}}},"required":["args"]}`),
		},
		Run: func(ctx context.Context, args json.RawMessage) (string, []string, error) {
			var in struct {
				Args []string `json:"args"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return "", nil, err
			}
			if len(in.Args) == 0 {
				return "", nil, fmt.Errorf("git args required")
			}
			switch in.Args[0] {
			case "status", "diff", "log", "add", "commit", "rev-parse", "show":
			default:
				return "", nil, fmt.Errorf("git subcommand not allowed: %s", in.Args[0])
			}
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, "git", in.Args...)
			cmd.Dir = root
			out, err := cmd.CombinedOutput()
			return RedactSecrets(string(out), pol.Secrets), nil, err
		},
	}
}

func confined(root, p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("empty path")
	}
	abs := p
	if !filepath.IsAbs(p) {
		abs = filepath.Join(root, p)
	}
	abs, err := filepath.Abs(abs)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	resolved, err := resolveExisting(abs)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realRoot, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes workspace")
	}
	return abs, nil
}

// resolveExisting evaluates symlinks on the deepest existing ancestor
// and re-appends the remainder, so a link inside the root that points
// outside is rejected even before the final component exists.
func resolveExisting(p string) (string, error) {
	dir := p
	for {
		if _, err := os.Lstat(dir); err == nil {
			real, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return "", err
			}
			if real == dir {
				return p, nil
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return "", err
			}
			return filepath.Join(real, rel), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return p, nil
		}
		dir = parent
	}
}

// shellDecision applies deny, then allow prefixes, then the policy:
// "deny" blocks, "ask" records and allows, anything else allows.
func shellDecision(command string, pol ShellPolicy) string {
	for _, d := range pol.Deny {
		if d != "" && strings.Contains(command, d) {
			return "deny"
		}
	}
	for _, a := range pol.Allow {
		if a != "" && (strings.HasPrefix(command, a) || strings.Contains(command, " "+a)) {
			return "allow"
		}
	}
	switch pol.Policy {
	case "deny":
		return "deny"
	case "ask":
		return "ask"
	default:
		return "allow"
	}
}

func changedFromDiff(diff string) []string {
	var files []string
	for _, f := range diffPaths(diff) {
		files = append(files, f)
	}
	return files
}

// diffPaths returns every path a diff can touch: +++ / --- targets and
// diff --git pairs, with a/ b/ prefixes and /dev/null dropped. A path
// without a b/ prefix is still a path, so it must be confined too.
func diffPaths(diff string) []string {
	var files []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(strings.Trim(p, `"'`))
		if p == "" || p == "/dev/null" {
			return
		}
		for _, pre := range []string{"a/", "b/"} {
			if strings.HasPrefix(p, pre) {
				p = strings.TrimPrefix(p, pre)
				break
			}
		}
		if !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- "):
			add(strings.TrimSpace(line[4:]))
		case strings.HasPrefix(line, "diff --git "):
			parts := strings.Fields(line[len("diff --git "):])
			for _, p := range parts {
				add(p)
			}
		case strings.HasPrefix(line, "rename to "), strings.HasPrefix(line, "copy to "):
			add(strings.TrimSpace(line[len("rename to "):]))
			add(strings.TrimSpace(line[len("copy to "):]))
		}
	}
	return files
}
