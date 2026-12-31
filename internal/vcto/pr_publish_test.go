package vcto

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Exercise the actual gh command boundary using the pinned worktree and
// controller receipt from TestPRDispatchRoundTrip, not a worker-supplied path.
func testPublishReview(t *testing.T, dispatch PRDispatchOptions, d prDecision, base string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PUB_LOG", filepath.Join(dir, "posts"))
	t.Setenv("PUB_HEAD", d.Head)
	t.Setenv("PUB_BASE", base)
	t.Setenv("PUB_PR", strconv.Itoa(d.Number))
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/bin/sh
set -eu
[ "$1" = api ] || exit 1
case "$2" in
user) printf '{"login":"publisher"}' ;;
repos/demo/api/pulls/$PUB_PR)
  printf '{"number":%s,"state":"open","draft":false,"user":{"login":"dev"},"head":{"sha":"%s","repo":{"full_name":"demo/api"}},"base":{"sha":"%s","repo":{"full_name":"demo/api"}}}' "$PUB_PR" "$PUB_HEAD" "$PUB_BASE" ;;
repos/demo/api/pulls/$PUB_PR/comments)
  [ "$3 $4 $5 $6" = "--method POST --input -" ] || exit 1
  printf 'post\n' >> "$PUB_LOG"
  cat > "$PUB_LOG.body"
  [ "${PUB_FAIL:-}" != denied ] || exit 1
  [ "${PUB_FAIL:-}" != timeout ] || exit 124
  printf '{"id":123}' ;;
repos/demo/api/pulls/comments/123)
  printf '{"id":123,"user":{"login":"publisher"},"pull_request_url":"https://api.github.com/repos/demo/api/pulls/%s",%s' "$PUB_PR" "${PUB_READBACK#\{}" ;;
*) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	o := PRPublishOptions{Repo: dispatch.Repo, RunID: d.Launch.RunID, DB: dispatch.DB, Checkout: dispatch.Checkout,
		Policy: PRPublishPolicy{Repo: dispatch.Repo, Authors: []string{"dev"}, Publisher: "publisher", AllowInline: true}}
	preview, err := PublishPRFinding(t.Context(), o)
	if err != nil || len(preview.Comments) != 1 {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	comment := preview.Comments[0]
	if comment.State != "preview" || comment.Path != "review.go" || comment.Line != 1 || comment.Side != "RIGHT" || comment.CommitID != d.Head || !strings.Contains(comment.Body, "private evidence") || comment.FindingID == "" {
		t.Fatalf("bad anchor or body: %+v", comment)
	}
	payload, err := json.Marshal(comment.inlinePayload)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PUB_READBACK", string(payload))
	o.Apply, o.ExpectedHead, o.Finding = true, d.Head, comment.FindingID
	refuse := func(bad PRPublishOptions) {
		t.Helper()
		if _, err := PublishPRFinding(t.Context(), bad); err == nil {
			t.Fatal("accepted unsafe publication")
		}
	}
	bad := o
	bad.ExpectedHead = ""
	refuse(bad)
	bad = o
	bad.Finding = ""
	refuse(bad)
	bad = o
	bad.Policy.Repo = "demo/other"
	refuse(bad)
	bad = o
	bad.Policy.AllowInline = false
	refuse(bad)
	bad = o
	bad.Policy.Publisher = "other"
	refuse(bad)
	bad = o
	bad.Policy.Authors = []string{"someone-else"}
	refuse(bad)
	bad = o
	bad.ExpectedHead = base
	refuse(bad)
	bad = o
	bad.Finding = "unpreviewed"
	refuse(bad)
	bad = o
	bad.RunID = "not-admitted"
	refuse(bad)
	t.Setenv("PUB_HEAD", base)
	refuse(o)
	t.Setenv("PUB_HEAD", d.Head)
	t.Setenv("PUB_BASE", d.Head)
	refuse(o)
	t.Setenv("PUB_BASE", base)
	data, err := os.ReadFile(d.AcceptedReportPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.AcceptedReportPath, []byte(strings.Replace(string(data), "private evidence", "altered", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	refuse(o)
	if err := os.WriteFile(d.AcceptedReportPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	l, err := OpenLedger(t.Context(), o.DB)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := l.SetPause(t.Context(), &Pause{Scope: PauseScopeRepository, Target: o.Repo, Reason: "operator hold", Until: now.Add(time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishPRFinding(t.Context(), o); err == nil || !strings.Contains(err.Error(), "operator hold") {
		t.Fatal("pause ignored", err)
	}
	if _, err := l.LiftPause(t.Context(), PauseScopeRepository, o.Repo, now); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(os.Getenv("PUB_LOG")); !os.IsNotExist(err) {
		t.Fatal("preview or refusal posted")
	}
	for _, mode := range []string{"denied", "timeout", "wrong body", "success"} {
		t.Run(mode, func(t *testing.T) {
			// A separate copy of the admission only, with no previous claims.
			opts := o
			// A ledger backup and its content-addressed report store form one
			// configured state directory; keep the copy beside that store.
			opts.DB = filepath.Join(filepath.Dir(o.DB), "ledger-"+strings.ReplaceAll(mode, " ", "-")+".db")
			original, err := os.ReadFile(o.DB)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(opts.DB, original, 0600); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(t.TempDir(), "posts")
			t.Setenv("PUB_LOG", log)
			t.Setenv("PUB_FAIL", mode)
			if mode == "wrong body" {
				t.Setenv("PUB_READBACK", strings.Replace(string(payload), "private evidence", "other", 1))
			}
			result, err := PublishPRFinding(t.Context(), opts)
			if mode == "success" {
				if err != nil || result.Comments[0].State != "published" || result.Comments[0].CommentID != 123 {
					t.Fatalf("publication: %+v %v", result, err)
				}
			} else if err == nil {
				t.Fatal("unverified post accepted")
			}
			replay, err := PublishPRFinding(t.Context(), opts)
			if mode == "success" {
				if err != nil || replay.Comments[0].State != "already_published" || replay.Comments[0].CommentID != 123 {
					t.Fatal("missing receipt", replay, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "inspect") {
				t.Fatal("uncertain claim not held", err)
			}
			posts, _ := os.ReadFile(log)
			body, _ := os.ReadFile(log + ".body")
			if string(posts) != "post\n" || string(body) != string(payload) {
				t.Fatalf("expected exactly one previewed POST, got %q %q", posts, body)
			}
		})
	}
}
