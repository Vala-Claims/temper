package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReviewNoticeDurableDedupAndEscalation(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1794960000, 0)
	ledger, err := OpenLedger(ctx, filepath.Join(t.TempDir(), "vcto.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	gate := ReviewGate{Repo: "demo/api", Number: 7, Head: strings.Repeat("a", 40), NeedsReview: true}
	channel, user := "C012345678", "U012345678"
	var threads []string
	post := func(_ context.Context, _, _, thread string) (slackReceipt, error) {
		threads = append(threads, thread)
		return slackReceipt{TS: fmt.Sprintf("%d.000001", now.Unix()), Permalink: "verified"}, nil
	}
	invoke := func(g ReviewGate, at time.Time, p reviewPoster, want string) {
		t.Helper()
		n, err := notifyReview(ctx, ledger, g, channel, user, at, time.Hour, p)
		if err != nil || n.State != want {
			t.Fatalf("want %s, got %+v %v", want, n, err)
		}
	}
	invoke(gate, now, post, "sent")
	invoke(gate, now.Add(time.Minute), post, "already_sent")
	invoke(gate, now.Add(2*time.Hour), post, "escalated")
	invoke(gate, now.Add(3*time.Hour), post, "already_escalated")
	if !slices.Equal(threads, []string{"", fmt.Sprintf("%d.000001", now.Unix())}) {
		t.Fatalf("unexpected posts %v", threads)
	}
	gate.Head = strings.Repeat("b", 40)
	if _, err := notifyReview(ctx, ledger, gate, channel, user, now, time.Hour, func(context.Context, string, string, string) (slackReceipt, error) {
		return slackReceipt{}, errors.New("unknown delivery")
	}); err == nil {
		t.Fatal("expected unknown outcome")
	}
	invoke(gate, now, post, "verification_required")
	gate.NeedsReview = false
	invoke(gate, now, post, "not_needed")
}

func TestSlackReviewPosterVerifiesExactThreadMessage(t *testing.T) {
	const channel = "C012345678"
	const parent = "1794960000.000001"
	const reply = "1794963600.000002"
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing auth")
		}
		switch r.URL.Path {
		case "/chat.postMessage":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["thread_ts"] != parent || body["channel"] != channel || body["unfurl_links"] != false {
				t.Errorf("unexpected post %v %v", body, err)
			}
			fmt.Fprintf(w, `{"ok":true,"channel":%q,"ts":%q,"message":{"thread_ts":%q}}`, channel, reply, parent)
		case "/chat.getPermalink":
			if r.URL.Query().Get("message_ts") != reply || r.URL.Query().Get("channel") != channel {
				t.Error("verification targets the wrong message")
			}
			fmt.Fprintf(w, `{"ok":true,"channel":%q,"permalink":"https://demo.slack.com/archives/%s/p1794963600000002"}`, channel, channel)
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	got, err := slackReviewPoster(server.Client(), server.URL+"/", "fixture")(context.Background(), channel, "review", parent)
	if err != nil || got.TS != reply || !slices.Equal(methods, []string{"POST /chat.postMessage", "GET /chat.getPermalink"}) {
		t.Fatalf("unexpected delivery %+v %v %v", got, err, methods)
	}
}

func TestProtectedMergeUsesExactHeadAndNoBypass(t *testing.T) {
	head := strings.Repeat("a", 40)
	commit := strings.Repeat("b", 40)
	for _, tc := range []struct {
		name, expected     string
		blocked, confirmed bool
	}{{"success", head, false, true}, {"wrong head", strings.Repeat("c", 40), false, false}, {"blocked", head, true, false}, {"not confirmed", head, false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			merged := false
			run := func(_ context.Context, args ...string) ([]byte, error) {
				switch args[0] + "/" + args[1] {
				case "pr/view":
					if merged {
						state := "OPEN"
						if tc.confirmed {
							state = "MERGED"
						}
						return []byte(fmt.Sprintf(`{"number":7,"state":%q,"headRefOid":%q,"mergedAt":"2026-11-18T01:00:00Z","mergeCommit":{"oid":%q}}`, state, head, commit)), nil
					}
					rd := "APPROVED"
					if tc.blocked {
						rd = "REVIEW_REQUIRED"
					}
					return []byte(fmt.Sprintf(`{"number":7,"headRefOid":%q,"baseRefName":"main","state":"OPEN","mergeStateStatus":"CLEAN","reviewDecision":%q,"mergeable":"MERGEABLE","author":{"login":"author"}}`, head, rd)), nil
				case "api/--hostname":
					return []byte(fmt.Sprintf(`[[{"id":1,"state":"APPROVED","commit_id":%q,"author_association":"MEMBER","submitted_at":"2026-11-18T00:00:00Z","user":{"login":"reviewer","type":"User"}}]]`, head)), nil
				case "pr/checks":
					return []byte(`[{"name":"test","bucket":"pass","state":"SUCCESS"}]`), nil
				case "pr/merge":
					if !slices.Equal(args, []string{"pr", "merge", "7", "-R", "github.com/demo/api", "--squash", "--match-head-commit", head}) {
						t.Fatalf("unsafe merge invocation %v", args)
					}
					merged = true
					return nil, nil
				default:
					t.Fatalf("unexpected command %v", args)
					return nil, nil
				}
			}
			got, err := protectedMerge(context.Background(), "demo/api", 7, tc.expected, nil, run)
			if tc.confirmed {
				if err != nil || got != commit {
					t.Fatalf("unexpected confirmed result %q %v", got, err)
				}
			} else if err == nil || got != "" {
				t.Fatalf("unexpected success %q %v", got, err)
			}
			if merged != (tc.expected == head && !tc.blocked) {
				t.Fatalf("unexpected merge attempt: %v", merged)
			}
		})
	}
}
