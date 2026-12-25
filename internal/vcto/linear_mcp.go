package vcto

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const linearMCPEndpoint = "https://mcp.linear.app/mcp"
const linearMCPBridge = "mcp-remote@0.16.6"

// LinearMCPConnection describes a completed handshake and discovered tool catalog.
type LinearMCPConnection struct {
	Endpoint string   `json:"endpoint"`
	Auth     string   `json:"auth"`
	Tools    []string `json:"tools"`
}

// ConnectLinearMCP authorizes the full Linear MCP via browser OAuth and checks
// that it advertises both issue reads and writes without invoking either.
func ConnectLinearMCP(ctx context.Context, profile string, stderr io.Writer) (LinearMCPConnection, error) {
	transport, err := linearMCPTransport(ctx, profile, stderr)
	if err != nil {
		return LinearMCPConnection{}, err
	}
	return inspectLinearMCP(ctx, linearMCPEndpoint, transport)
}

// ValidateLinearProfile checks a profile before setup or an OAuth connection.
func ValidateLinearProfile(profile string) error {
	if !teamPattern.MatchString(profile) {
		return fmt.Errorf("invalid Linear MCP profile (use letters, digits, underscores or hyphens)")
	}
	return nil
}

func linearMCPTransport(ctx context.Context, profile string, stderr io.Writer) (mcp.Transport, error) {
	if err := ValidateLinearProfile(profile); err != nil {
		return nil, err
	}
	bridge, err := linearOAuthBridge(ctx, profile, stderr)
	if err != nil {
		return nil, err
	}
	return &mcp.CommandTransport{Command: bridge}, nil
}

// isHeadless reports whether the process runs without a windowing session.
func isHeadless() bool {
	switch runtime.GOOS {
	case "linux":
		return os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == ""
	case "darwin", "windows":
		return false
	}
	return os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == ""
}

// linearOAuthBridge starts mcp-remote for the Linear MCP. On a machine with
// no windowing session (headless Linux), the same flow still works: the
// bridge prints the authorization URL, the operator opens it on any device,
// and pastes the code back on stdin. The mode is logged so an operator can
// tell why no browser popped up.
func linearOAuthBridge(ctx context.Context, profile string, stderr io.Writer) (*exec.Cmd, error) {
	npx, err := findNpx()
	if err != nil {
		return nil, fmt.Errorf("Linear MCP OAuth requires Node.js/npx: %w", err)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("locate Linear MCP profile directory: %w", err)
	}
	dir := filepath.Join(base, "temper", "linear-mcp", profile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create Linear MCP profile directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("Linear MCP profile directory must be private (0700): %s", dir)
	}
	cmd := exec.CommandContext(ctx, npx, "--yes", "--registry=https://registry.npmjs.org", linearMCPBridge, linearMCPEndpoint,
		"--transport", "http-only", "--static-oauth-client-metadata", `{"client_name":"Temper","scope":"read write"}`)
	cmd.Stderr = newMCPRemoteLogFilter(stderr)
	// No prompt is printed here: with a stored token the bridge connects
	// silently, and when interactive authorization is actually required the
	// bridge prints its own URL and prompt to stderr (passed through above).
	cmd.Env = []string{
		"MCP_REMOTE_CONFIG_DIR=" + dir,
		"PATH=" + pathWithDir(os.Getenv("PATH"), filepath.Dir(npx)),
	}
	// The OAuth subprocess does not need Temper's provider keys or API tokens.
	// PATH is set above so a Dock-launched app, whose PATH omits the shell's
	// Node install, can still execute the npx shebang's node.
	for _, key := range []string{"HOME", "USERPROFILE", "SystemRoot", "TMPDIR", "TEMP", "LANG", "DISPLAY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	return cmd, nil
}

// findNpx locates npx for a process whose PATH is the Dock default. A shell
// session already has it; a GUI relaunch does not.
func findNpx() (string, error) {
	if p, err := exec.LookPath("npx"); err == nil {
		return p, nil
	}
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "npx"),
			filepath.Join(home, ".volta", "bin", "npx"),
			filepath.Join(home, "bin", "npx"),
		)
		nvm := filepath.Join(home, ".nvm", "versions", "node")
		if entries, err := os.ReadDir(nvm); err == nil {
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				if entry.IsDir() {
					names = append(names, entry.Name())
				}
			}
			slices.Sort(names)
			for i := len(names) - 1; i >= 0; i-- {
				candidates = append(candidates, filepath.Join(nvm, names[i], "bin", "npx"))
			}
		}
	}
	candidates = append(candidates, "/opt/homebrew/bin/npx", "/usr/local/bin/npx")
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		return candidate, nil
	}
	return "", fmt.Errorf("exec: \"npx\": executable file not found in $PATH or the usual Node install locations")
}

// AugmentProcessPATH puts the usual user and Homebrew tool directories on
// PATH. A Dock-launched app inherits a short PATH, so gh, npx, and git are
// invisible even though a terminal session finds them.
func AugmentProcessPATH() {
	os.Setenv("PATH", augmentedPATH(os.Getenv("PATH")))
}

func augmentedPATH(path string) string {
	home, _ := os.UserHomeDir()
	var dirs []string
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".opencode", "bin"),
			filepath.Join(home, "bin"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, ".volta", "bin"),
		)
		nvm := filepath.Join(home, ".nvm", "versions", "node")
		if entries, err := os.ReadDir(nvm); err == nil {
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				if entry.IsDir() {
					names = append(names, entry.Name())
				}
			}
			slices.Sort(names)
			for i := len(names) - 1; i >= 0; i-- {
				dirs = append(dirs, filepath.Join(nvm, names[i], "bin"))
			}
		}
	}
	dirs = append(dirs, "/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin")
	out := path
	for _, dir := range dirs {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		out = pathWithDir(out, dir)
	}
	return out
}

var mcpRemoteNoise = regexp.MustCompile(`^\s*\[\d+\]`)

// mcpRemoteLogFilter drops the bridge's connection trace. The CLI still
// returns the real failure on its own stderr.
type mcpRemoteLogFilter struct {
	dst io.Writer
	buf []byte
}

func newMCPRemoteLogFilter(dst io.Writer) io.Writer {
	if dst == nil {
		return io.Discard
	}
	return &mcpRemoteLogFilter{dst: dst}
}

func (f *mcpRemoteLogFilter) Write(p []byte) (int, error) {
	f.buf = append(f.buf, p...)
	for {
		i := bytes.IndexByte(f.buf, '\n')
		if i < 0 {
			break
		}
		line := f.buf[:i]
		f.buf = f.buf[i+1:]
		if mcpRemoteNoise.Match(line) || mcpRemoteJSON(line) {
			continue
		}
		if _, err := f.dst.Write(append(append([]byte{}, line...), '\n')); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

func mcpRemoteJSON(line []byte) bool {
	s := bytes.TrimSpace(line)
	if len(s) == 0 {
		return true
	}
	switch s[0] {
	case '{', '}', '"', '[', ']':
		return true
	default:
		return false
	}
}

func pathWithDir(path, dir string) string {
	if dir == "" {
		return path
	}
	for _, entry := range strings.Split(path, string(os.PathListSeparator)) {
		if entry == dir {
			return path
		}
	}
	if path == "" {
		return dir
	}
	return dir + string(os.PathListSeparator) + path
}

func openLinearMCPSession(ctx context.Context, transport mcp.Transport) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "Temper"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to Linear MCP: %w", err)
	}
	return session, nil
}

func inspectLinearMCP(ctx context.Context, endpoint string, transport mcp.Transport) (LinearMCPConnection, error) {
	session, err := openLinearMCPSession(ctx, transport)
	if err != nil {
		return LinearMCPConnection{}, err
	}
	defer session.Close()

	result := LinearMCPConnection{Endpoint: endpoint, Auth: "oauth", Tools: []string{}}
	seen := make(map[string]bool)
	cursor := ""
	for range 100 {
		page, err := session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return LinearMCPConnection{}, fmt.Errorf("list Linear MCP tools: %w", err)
		}
		for _, tool := range page.Tools {
			if tool == nil || tool.Name == "" {
				return LinearMCPConnection{}, errors.New("Linear MCP returned an invalid tool")
			}
			result.Tools = append(result.Tools, tool.Name)
		}
		cursor = page.NextCursor
		if cursor == "" {
			if !linearToolsAdvertiseReadWrite(result.Tools) {
				return LinearMCPConnection{}, errors.New("Linear MCP did not advertise issue read and write tools; check workspace access and OAuth consent")
			}
			slices.Sort(result.Tools)
			result.Tools = slices.Compact(result.Tools)
			return result, nil
		}
		if seen[cursor] {
			return LinearMCPConnection{}, errors.New("Linear MCP tool pagination did not advance")
		}
		seen[cursor] = true
	}
	return LinearMCPConnection{}, errors.New("Linear MCP tool pagination exceeded its limit")
}

// linearToolsAdvertiseReadWrite reports whether the advertised catalog
// includes an issue read and an issue write. Linear renamed its advertised
// tools from snake_case (list_issues, save_issue) to PascalCase (ListIssues,
// CreateIssue, UpdateIssue) while keeping the legacy names callable, so
// either generation satisfies verification; callers keep the legacy aliases.
func linearToolsAdvertiseReadWrite(tools []string) bool {
	hasRead := slices.Contains(tools, "list_issues") || slices.Contains(tools, "ListIssues")
	hasWrite := slices.Contains(tools, "save_issue") || slices.Contains(tools, "CreateIssue") || slices.Contains(tools, "UpdateIssue")
	return hasRead && hasWrite
}
