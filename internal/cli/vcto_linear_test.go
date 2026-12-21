package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func TestVCTOLinearStatus(t *testing.T) {
	inspect := func(ctx context.Context, profile string, _ io.Writer) (vcto.LinearMCPConnection, error) {
		if profile != "vala" {
			t.Fatalf("profile=%q", profile)
		}
		return vcto.LinearMCPConnection{Endpoint: "https://mcp.linear.app/mcp", Auth: "oauth", Tools: []string{"list_issues", "save_issue"}}, nil
	}
	cmd := vctoLinearCmd(inspect)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"status", "--profile", "vala"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got["connected"] != true {
		t.Fatalf("unexpected status: %s (%v)", out.String(), err)
	}
}

func TestVCTOLinearConnect(t *testing.T) {
	cmd := vctoLinearCmd(func(ctx context.Context, profile string, stderr io.Writer) (vcto.LinearMCPConnection, error) {
		if _, ok := ctx.Deadline(); !ok || profile != "vala" {
			t.Fatal("unexpected Linear connection options")
		}
		return vcto.LinearMCPConnection{Auth: "oauth", Tools: []string{"get_issue"}}, nil
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"connect", "--profile", "vala"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got vcto.LinearMCPConnection
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Auth != "oauth" || len(got.Tools) != 1 || got.Tools[0] != "get_issue" {
		t.Fatalf("unexpected result: %s (%v)", out.String(), err)
	}
}
