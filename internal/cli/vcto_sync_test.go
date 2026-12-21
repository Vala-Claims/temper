package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/vcto"
)

func TestVCTOSyncCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vcto.db")
	fail, calls := false, 0
	opens, closes := 0, 0
	github := func(_ context.Context, repo string) ([]vcto.ObservedPR, error) {
		calls++
		if fail && repo == "demo/web" {
			return nil, errors.New("second repository is unavailable")
		}
		return []vcto.ObservedPR{{PullRequest: vcto.PullRequest{Repo: repo, Number: 42, Title: "Test", State: "open"}, Head: "abc", Branch: "work/demo-42-example"}}, nil
	}
	linear := func(_ context.Context, profile string, _ io.Writer) (func(context.Context, string) ([]vcto.ObservedIssue, error), func() error, error) {
		opens++
		if profile != "vala" {
			t.Fatal("unexpected OAuth profile")
		}
		return func(_ context.Context, team string) ([]vcto.ObservedIssue, error) {
			calls++
			at := time.Now().Add(-time.Hour)
			return []vcto.ObservedIssue{{ID: "stable", Identifier: "DEMO-42", Team: team, Title: "Test", State: "done", UpdatedAt: at, CompletedAt: at}}, nil
		}, func() error { closes++; return nil }, nil
	}
	run := func(extra ...string) (vcto.ReconcileView, error) {
		var out bytes.Buffer
		cmd := newVCTOSyncCmd(github, linear)
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SilenceErrors = true
		cmd.SilenceUsage = true
		cmd.SetArgs(append([]string{"--db", path, "--repo", "Demo/API", "--repo", "demo/web", "--linear-team", "team-id", "--profile", "vala"}, extra...))
		err := cmd.Execute()
		if err != nil {
			if out.Len() != 0 {
				t.Fatalf("partial scan returned a view: %s", &out)
			}
			return vcto.ReconcileView{}, err
		}
		var view vcto.ReconcileView
		if err := json.Unmarshal(out.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		return view, nil
	}
	live, err := run()
	if err != nil || live.Cached || len(live.OpenPRs) != 2 || len(live.Links) != 2 || live.CompletedLast24h != 1 {
		t.Fatalf("unexpected sync: %+v %v", live, err)
	}
	if live.ActiveRepo != "Demo/API" || len(live.EnrolledRepos) != 2 || live.EnrolledRepos[1] != "demo/web" || len(live.EnrolledTeams) != 1 || live.EnrolledTeams[0] != "team-id" {
		t.Fatalf("unexpected repository scope: %+v", live)
	}
	t.Log("complete scan: two PRs, two candidate links, one completed issue")
	fail = true
	if _, err := run(); err == nil {
		t.Fatal("partial reconciliation unexpectedly succeeded")
	}
	before := calls
	cached, err := run("--cached")
	if err != nil || !cached.Cached || calls != before || len(cached.OpenPRs) != 2 || cached.Sources != live.Sources || cached.ActiveRepo != live.ActiveRepo {
		t.Fatalf("unexpected cache: %+v %v; calls %d -> %d", cached, err, before, calls)
	}
	if opens != 2 || closes != 2 {
		t.Fatalf("expected one OAuth session per live sync and none for cache: opened %d, closed %d", opens, closes)
	}
	t.Log("partial scan preserved the last complete snapshot; cached read made no upstream calls")

	// Live syncs appended exactly one fact row (the failed pass appended
	// nothing); the cached read appended nothing; the snapshot's own JSON
	// shape is unchanged by the history layer.
	histArgs := []string{"--history", "--db", path, "--repo", "Demo/API", "--repo", "demo/web", "--linear-team", "team-id"}
	var historyOut bytes.Buffer
	var discard bytes.Buffer
	badFlag := append([]string{"--cached"}, histArgs...)
	cmdCached := newVCTOSyncCmd(github, linear)
	cmdCached.SetArgs(badFlag)
	cmdCached.SetErr(&discard)
	cmdCached.SetOut(&discard)
	if err := cmdCached.Execute(); err == nil {
		t.Fatal("--history accepted --cached")
	}
	badWorkers := append(histArgs, "--workers", "unused.json")
	cmdWorkers := newVCTOSyncCmd(github, linear)
	cmdWorkers.SetArgs(badWorkers)
	cmdWorkers.SetErr(&discard)
	cmdWorkers.SetOut(&discard)
	if err := cmdWorkers.Execute(); err == nil {
		t.Fatal("--history accepted --workers")
	}
	badCheckout := append(histArgs, "--checkout", t.TempDir())
	cmdCheckout := newVCTOSyncCmd(github, linear)
	cmdCheckout.SetArgs(badCheckout)
	cmdCheckout.SetErr(&discard)
	cmdCheckout.SetOut(&discard)
	if err := cmdCheckout.Execute(); err == nil {
		t.Fatal("--history accepted --checkout")
	}
	var badWindow bytes.Buffer
	cmdWindow := newVCTOSyncCmd(github, linear)
	cmdWindow.SetArgs(append(append([]string{}, histArgs...), "--window", "not-a-duration"))
	cmdWindow.SetErr(&badWindow)
	if err := cmdWindow.Execute(); err == nil {
		t.Fatal("--history accepted a non-duration window")
	}
	cmdHistory := newVCTOSyncCmd(github, linear)
	cmdHistory.SetArgs(histArgs)
	cmdHistory.SetOut(&historyOut)
	cmdHistory.SetErr(&discard)
	if err := cmdHistory.Execute(); err != nil {
		t.Fatal(err)
	}
	var seriesDoc struct {
		Window string              `json:"window"`
		Series []vcto.SnapshotFact `json:"series"`
	}
	if err := json.Unmarshal(historyOut.Bytes(), &seriesDoc); err != nil {
		t.Fatalf("history output: %v (%s)", err, &historyOut)
	}
	if seriesDoc.Window != "48h0m0s" || len(seriesDoc.Series) != 1 || seriesDoc.Series[0].OpenPRs != 2 || seriesDoc.Series[0].Completed24h != 1 {
		t.Fatalf("unexpected history series: %+v", seriesDoc)
	}
	// The fact stores the issue identifiers behind the counts.
	if seriesDoc.Series[0].BacklogTotal != 0 || seriesDoc.Series[0].New24h != nil {
		t.Fatalf("fixture issues carry no createdAt; new-24h must be absent: %+v", seriesDoc.Series[0])
	}

	fail = false
	outFile := filepath.Join(t.TempDir(), "snapshot.json")
	var syncDiscard bytes.Buffer
	cmdOutput := newVCTOSyncCmd(github, linear)
	cmdOutput.SetArgs([]string{"--db", path, "--repo", "Demo/API", "--repo", "demo/web", "--linear-team", "team-id", "--profile", "vala", "--output", outFile})
	cmdOutput.SetOut(&syncDiscard)
	cmdOutput.SetErr(&syncDiscard)
	if err := cmdOutput.Execute(); err != nil {
		t.Fatalf("--output sync: %v", err)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	var fromFile vcto.ReconcileView
	if err := json.Unmarshal(raw, &fromFile); err != nil {
		t.Fatal(err)
	}
	if len(fromFile.OpenPRs) != 2 || fromFile.ActiveRepo != "Demo/API" {
		t.Fatalf("unexpected --output view: %+v", fromFile)
	}

	// --operations attaches the read-only rollup to the existing snapshot.
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	now := time.Now().UTC()
	watchPath := filepath.Join(t.TempDir(), "pr-watch.json")
	watchDoc, _ := json.Marshal(map[string]any{
		"version": 1, "repo": "Demo/API", "last_change": now.Add(-5 * time.Minute),
		"prs": map[string]any{"42": map[string]any{
			"state": "OPEN", "head": head, "items": map[string]any{"draft": map[string]any{"state": "false"}},
		}},
		"jobs": []any{map[string]any{
			"id": "pr-test", "action": "review", "number": 42, "head": head,
			"observed_at": now.Add(-5 * time.Minute),
		}},
	})
	if err := os.WriteFile(watchPath, watchDoc, 0600); err != nil {
		t.Fatal(err)
	}
	opsView, err := run("--operations", "--watch-state", watchPath)
	if err != nil {
		t.Fatalf("operations sync: %v", err)
	}
	if opsView.Operations == nil || opsView.Operations.Queue.Depth != 1 || opsView.Operations.DistinctPRs < 1 ||
		!opsView.Operations.Sources.Watch.Present || opsView.Operations.Sources.Runs.Present {
		t.Fatalf("unexpected operations view: %+v", opsView.Operations)
	}
	badHistory := append(append([]string{}, histArgs...), "--operations")
	cmdBadOps := newVCTOSyncCmd(github, linear)
	cmdBadOps.SetArgs(badHistory)
	cmdBadOps.SetOut(&discard)
	cmdBadOps.SetErr(&discard)
	if err := cmdBadOps.Execute(); err == nil {
		t.Fatal("--history accepted --operations")
	}
}
