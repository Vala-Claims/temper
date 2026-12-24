package prsandbox

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
)

const bridgePath = "/bin/temper-pr-bridge"

const (
	modelContextWindow  = 524288
	maxModelReplyTokens = 32768
)

func modelsYAML(baseURL, model string) ([]byte, error) {
	provider := map[string]any{
		"baseUrl": baseURL, "api": "openai-completions", "apiKey": "local-only",
		"models": []any{map[string]any{
			"id": model, "name": model, "input": []string{"text"},
			"contextWindow": modelContextWindow, "maxTokens": maxModelReplyTokens,
		}},
	}
	return json.Marshal(map[string]any{"providers": map[string]any{"spark": provider}})
}

// RunBridge handles only the private re-exec inside Bubblewrap. OMP needs an
// HTTP URL, but only this namespace's loopback interface is reachable. The
// controller (not this untrusted side) enforces every request restriction.
func RunBridge() {
	if len(os.Args) != 4 || os.Args[0] != bridgePath {
		return
	}
	if bridge(os.Args[1], os.Args[2], os.Args[3]) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func bridge(action, model, goal string) error {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				up, err := net.Dial("unix", "/spark.sock")
				if err != nil {
					return
				}
				defer up.Close()
				go func() { _, _ = io.Copy(up, c); _ = up.(*net.UnixConn).CloseWrite() }()
				_, _ = io.Copy(c, up)
			}()
		}
	}()
	// JSON is valid YAML. OMP needs explicit context and reply limits,
	// otherwise it asks for a reply budget larger than Spark's context window.
	b, err := modelsYAML("http://"+ln.Addr().String()+"/v1", model)
	if err != nil {
		return err
	}
	dir := "/home/worker/.omp/agent"
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "models.yml"), b, 0600); err != nil {
		return err
	}
	prompt := goal
	inputFile, inputLabel := "", ""
	switch action {
	case "review", "incremental":
		// Review only the controller-generated pinned diff; avoid exposing
		// the whole repository to the small model and prevent file-read loops.
		inputFile, inputLabel = diffName, "pinned diff"
	case "classify":
		// The bounded, author-free comment batch is the only input a
		// classification worker needs; never expose the source tree.
		inputFile, inputLabel = "pr-comments.json", "bounded comment input"
	case "investigate":
		// The bounded, redacted failing-check evidence is the only input an
		// investigation worker needs.
		inputFile, inputLabel = "pr-checks.json", "bounded failing-check input"
	}
	if inputFile != "" {
		input, err := os.ReadFile("/work/" + inputFile)
		if err != nil {
			return err
		}
		fence := "text"
		if inputFile == diffName {
			fence = "diff"
		}
		extra := ""
		if inputFile == diffName {
			extra = "\n\nThe complete diff is included below; do not call read on temper-pr.diff."
		} else {
			extra = "\n\nThe complete " + inputLabel + " is included below; do not call read on " + inputFile + "."
		}
		prompt += "\n\nWrite the JSON report using the absolute path /work/.temper-output/temper-pr-report.json." + extra +
			"\n```" + fence + "\n" + string(input) + "\n```\n"
		const promptPath = "/home/worker/task.md"
		if err := os.WriteFile(promptPath, []byte(prompt), 0600); err != nil {
			return err
		}
		prompt = "@" + promptPath
	}
	// Repository instructions are untrusted PR content. Do not load AGENTS.md,
	// rules or LSP discovery into the sandboxed worker. Report-only jobs get
	// only the tools needed to write their output; no shell is exposed.
	cmd := exec.Command("/bin/omp", ompArgs(action, model, prompt)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// workerMaxTime bounds one sandboxed OMP turn so a wedged model/tool loop
// exits with a failure instead of retaining dispatch capacity indefinitely.
const workerMaxTime = "15m"

func ompArgs(action, model, prompt string) []string {
	return []string{
		"--print", "--mode", "json", "--model", "spark/" + model,
		"--cwd", "/work", "--offline", "--no-session",
		"--no-extensions", "--no-skills", "--no-context-files", "--no-rules", "--no-lsp",
		"--no-tools", "--tools", workerTools(action),
		"--auto-approve", "--max-time", workerMaxTime,
		prompt,
	}
}

func workerTools(action string) string {
	if action == "remediate" || action == "conflict" {
		return "read,edit,write,grep,glob"
	}
	if action == "review" || action == "incremental" || action == "classify" || action == "investigate" {
		return "write"
	}
	return "read,write"
}
