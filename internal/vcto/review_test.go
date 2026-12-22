package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReviewGate(t *testing.T) {
	head := strings.Repeat("a", 40)
	p := reviewPR{Number: 7, HeadRefOid: head, State: "OPEN", MergeStateStatus: "CLEAN", Mergeable: "MERGEABLE", ReviewDecision: "APPROVED", BaseRefName: "main"}
	p.Author.Login = "author"
	good := githubReview{ID: 1, State: "APPROVED", Commit: head, Association: "MEMBER", Submitted: time.Unix(10, 0)}
	good.User.Login, good.User.Type = "reviewer", "User"
	stale := good
	stale.Commit = strings.Repeat("b", 40)
	self := good
	self.User.Login = p.Author.Login
	bot := good
	bot.User.Login, bot.User.Type = "ci[bot]", "Bot"
	denied := good
	denied.ID = 2
	denied.State = "CHANGES_REQUESTED"
	denied.Submitted = time.Unix(11, 0)
	checks := []requiredCheck{{Name: "Test", Bucket: "pass", State: "SUCCESS"}}
	for _, tc := range []struct {
		name    string
		reviews []githubReview
		checks  []requiredCheck
		bots    []string
		ready   bool
	}{
		{"ready", []githubReview{good}, checks, nil, true},
		{"stale", []githubReview{stale}, checks, nil, false},
		{"self review", []githubReview{self}, checks, nil, false},
		{"missing checks", []githubReview{good}, nil, nil, false},
		{"pending checks", []githubReview{good}, []requiredCheck{{Name: "Test", Bucket: "pending", State: "IN_PROGRESS"}}, nil, false},
		{"skipped check", []githubReview{good}, []requiredCheck{{Name: "Test", Bucket: "pass", State: "SUCCESS"}, {Name: "Browser", Bucket: "skipping", State: "SKIPPED"}}, nil, true},
		{"untrusted bot", []githubReview{bot}, checks, nil, false},
		{"trusted bot", []githubReview{bot}, checks, []string{"ci[bot]"}, true},
		{"changes requested unordered", []githubReview{denied, good}, checks, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out ReviewGate
			evaluateReviewGate(&out, p, tc.reviews, tc.checks, tc.bots)
			if out.Ready != tc.ready {
				t.Fatalf("unexpected readiness: %+v", out)
			}
		})
	}
	t.Run("required checks fallback", func(t *testing.T) {
		result, err := inspectReviewGate(context.Background(), "demo/api", 7, nil, func(_ context.Context, args ...string) ([]byte, error) {
			if slices.Contains(args, "view") {
				return json.Marshal(p)
			}
			if args[0] == "api" {
				return json.Marshal([][]githubReview{{good}})
			}
			if slices.Contains(args, "--required") {
				return nil, errors.New("no required checks reported on this pull request")
			}
			return json.Marshal([]requiredCheck{{Name: "Test", Bucket: "pass", State: "SUCCESS"}})
		})
		if err != nil || !result.Ready || !result.ChecksGreen || !result.Reviewed {
			t.Fatalf("fallback result: %+v %v", result, err)
		}
	})
	t.Run("head changes mid-read", func(t *testing.T) {
		reads := 0
		result, err := inspectReviewGate(context.Background(), "demo/api", 7, nil, func(_ context.Context, args ...string) ([]byte, error) {
			if slices.Contains(args, "view") {
				reads++
				copy := p
				if reads > 1 {
					copy.HeadRefOid = stale.Commit
				}
				return json.Marshal(copy)
			}
			if args[0] == "api" {
				return json.Marshal([][]githubReview{{good}})
			}
			return json.Marshal(checks)
		})
		if err != nil || result.Ready || len(result.Blockers) != 1 || !strings.Contains(result.Blockers[0], "changed during inspection") {
			t.Fatalf("unexpected result %+v %v", result, err)
		}
	})
}

func TestReviewGateStaleChangesRequested(t *testing.T) {
	head := strings.Repeat("a", 40)
	old := strings.Repeat("b", 40)
	p := reviewPR{Number: 7, HeadRefOid: head, State: "OPEN", MergeStateStatus: "CLEAN", Mergeable: "MERGEABLE", ReviewDecision: "CHANGES_REQUESTED", BaseRefName: "main"}
	p.Author.Login = "author"
	stale := githubReview{ID: 1, NodeID: "PRR_stale", State: "CHANGES_REQUESTED", Commit: old, Association: "NONE", Submitted: time.Unix(10, 0)}
	stale.User.Login, stale.User.Type = "cursor[bot]", "Bot"
	approval := githubReview{ID: 2, NodeID: "PRR_approval", State: "APPROVED", Commit: head, Association: "MEMBER", Submitted: time.Unix(20, 0)}
	approval.User.Login, approval.User.Type = "kyle", "User"
	checks := []requiredCheck{{Name: "Test", Bucket: "pass", State: "SUCCESS"}}
	var out ReviewGate
	evaluateReviewGate(&out, p, []githubReview{stale, approval}, checks, nil)
	if out.CurrentChangesRequested || !slices.Equal(out.StaleChangesRequested, []string{"cursor[bot]"}) || len(out.staleReviewIDs) != 1 || !slices.Equal(out.Approvals, []string{"kyle"}) || out.Ready {
		t.Fatalf("stale change request gate = %+v", out)
	}
	current := stale
	current.ID, current.NodeID, current.Commit = 3, "PRR_current", head
	var out2 ReviewGate
	evaluateReviewGate(&out2, p, []githubReview{current, approval}, checks, nil)
	if !out2.CurrentChangesRequested || len(out2.StaleChangesRequested) != 0 || len(out2.staleReviewIDs) != 0 {
		t.Fatalf("current change request gate = %+v", out2)
	}
}
