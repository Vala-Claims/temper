package vcto

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/arbiter"
	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/provider"
)

// AskResult is the read-only answer to one operator question: the
// deterministic facts gathered from the stores, the model's answer over
// them, and exactly which provider/model produced it. There is no write
// path anywhere here — an intent that needs a change is answered with the
// *named CLI command*, verbatim, never executed.
type AskResult struct {
	Question string   `json:"question"`
	Facts    AskFacts `json:"facts"`
	Answer   string   `json:"answer"`
	Provider string   `json:"provider"`
	Model    string   `json:"model"`
	Caveats  []string `json:"caveats,omitempty"`
}

// AskFacts is the deterministic store projection one ask consults.
type AskFacts struct {
	Repo         string   `json:"repo"`
	Backlog      int      `json:"backlog_total"`
	Completed24h int      `json:"completed_24h"`
	OpenPRs      int      `json:"open_prs"`
	InReview     int      `json:"in_review"`
	InProgress   int      `json:"in_progress"`
	Paused       []string `json:"paused,omitempty"`
	HeldClaims   []string `json:"held_claims,omitempty"`
	RecentRuns   []string `json:"recent_runs,omitempty"`
	// RecentMerges are the most recent verified merges from the journal
	// (same source as the dashboard automation rollup), newest first.
	RecentMerges []AutomationMerge `json:"recent_merges,omitempty"`
	LinearFresh  bool              `json:"linear_fresh"`
	GeneratedAt  time.Time         `json:"generated_at"`
}

// GatherAskFacts gathers the stores, then asks the configured provider to answer the
// question strictly from those facts. Sources that cannot be read are
// reported as caveats — a missing fact is absent, never invented.
func GatherAskFacts(ctx context.Context, ledger *Ledger, scope Enrollment, now time.Time) (AskFacts, []string, error) {
	facts := AskFacts{Repo: strings.Join(scope.repos, ","), GeneratedAt: now.UTC(), LinearFresh: true}
	var caveats []string
	if cached, err := ledger.Cached(ctx, scope, now); err == nil {
		facts.Backlog = BacklogTotalOf(cached)
		facts.Completed24h = cached.CompletedLast24h
		facts.OpenPRs = len(cached.OpenPRs)
		facts.InReview = len(cached.InReview)
		facts.InProgress = len(cached.InProgress)
		facts.GeneratedAt = cached.GeneratedAt
	} else {
		caveats = append(caveats, "no cached observation for this enrollment — run temper vcto sync once for Linear/GitHub counts")
	}
	if pauses, err := ledger.ActivePauses(ctx, now); err == nil {
		for _, p := range pauses {
			facts.Paused = append(facts.Paused, p.Describe())
		}
	} else {
		caveats = append(caveats, "pauses unreadable: "+err.Error())
	}
	var claims []DispatchClaim
	if cs, err := ledger.DispatchClaims(ctx); err == nil {
		claims = cs
		for _, c := range claims {
			if c.Held {
				held := fmt.Sprintf("job %s on worker %s (repo %s, role %s, held since %s)", c.Job, c.Worker, c.Repo, c.Role, c.HeldSince.Format(time.RFC3339))
				facts.HeldClaims = append(facts.HeldClaims, held)
			}
		}
	} else {
		caveats = append(caveats, "claims unreadable: "+err.Error())
	}
	if snap, err := LoadAutomationSnapshot(ctx, ledger, scope, claims, now); err == nil {
		facts.RecentMerges = snap.Merges
	} else {
		caveats = append(caveats, "recent merges unreadable: "+err.Error())
	}
	return facts, caveats, nil
}

// BacklogTotalOf counts the open (non-done, non-canceled) issues across
// review/progress/other — the cached view only projects review+progress
// slices, so the backlog counts the issue-shaped states it does carry.
func BacklogTotalOf(view ReconcileView) int {
	return len(view.InReview) + len(view.InProgress)
}

// ComposeAskPrompt renders the locked instruction block: facts-only, cited,
// read-only, name-the-command instead of acting.
func ComposeAskPrompt(question string, facts AskFacts, caveats []string, runs []string) string {
	var b strings.Builder
	b.WriteString("You are the temper software-factory status read-out. Answer the operator's question using ONLY the FACTS below. Cite the exact row or field for each claim (for example: 'per the cached sync', 'per the ledger claim job X'). You are strictly READ-ONLY: if the question implies any change — pausing, merging, dispatching — answer with the exact CLI command the operator would run instead of claiming you ran it. If the facts do not cover the question, say exactly that.\n\nFACTS:\n")
	b.WriteString(fmt.Sprintf("repository scope: %s\nbacklog (in review + in progress from the last complete sync): %d (in_review %d, in_progress %d)\nopen PRs: %d\ncompleted-in-last-24h: %d\n", facts.Repo, facts.Backlog, facts.InReview, facts.InProgress, facts.OpenPRs, facts.Completed24h))
	b.WriteString(fmt.Sprintf("sync generated at: %s\n", facts.GeneratedAt.Format(time.RFC3339)))
	if len(facts.Paused) > 0 {
		for _, p := range facts.Paused {
			b.WriteString("pause: " + p + "\n")
		}
	} else {
		b.WriteString("pauses: none active\n")
	}
	if len(facts.HeldClaims) > 0 {
		for _, c := range facts.HeldClaims {
			b.WriteString("held claim: " + c + "\n")
		}
	} else {
		b.WriteString("held claims: none\n")
	}
	if len(facts.RecentMerges) > 0 {
		for _, m := range facts.RecentMerges {
			b.WriteString(fmt.Sprintf("recent merge: %s#%d at %s (commit %s)\n", m.Repo, m.PR, m.At.Format(time.RFC3339), m.MergeCommit))
		}
	} else {
		b.WriteString("recent merges: none recorded\n")
	}
	for _, r := range runs {
		b.WriteString("recent run: " + r + "\n")
	}
	for _, c := range caveats {
		b.WriteString("caveat: " + c + "\n")
	}
	b.WriteString("\nQUESTION: " + question)
	return b.String()
}

// AskCompletion runs one bounded provider completion — the factory's
// configured model answers in one shot; no tools are offered, so no tool
// call exists to write anything with.
func AskCompletion(ctx context.Context, cfg config.Config, providerName, model string, question string, facts AskFacts, caveats []string, runs []string) (string, string, string, error) {
	prompt := ComposeAskPrompt(question, facts, caveats, runs)
	st := provider.Discover(ctx, cfg)
	tried := map[string]bool{}
	var reasons []string
	next := func() (string, bool) {
		if providerName != "" && !tried[providerName] {
			tried[providerName] = true
			return providerName, true
		}
		cand, why, ok := arbiter.NextInChain(cfg, tried, st)
		reasons = append(reasons, why...)
		if !ok {
			return "", false
		}
		tried[cand.ID] = true
		return cand.ID, true
	}
	for id, ok := next(); ok; id, ok = next() {
		p, err := provider.FromConfig(cfg, id)
		if err != nil {
			reasons = append(reasons, "provider "+id+": "+err.Error())
			continue
		}
		m := model
		if m == "" {
			m = provider.DefaultModel(cfg, id)
		}
		ch, gErr := p.Generate(ctx, provider.Request{Model: m, Messages: []provider.Message{
			{Role: "user", Content: prompt},
		}, MaxTokens: 700})
		if gErr != nil {
			reasons = append(reasons, "provider "+id+" generate: "+gErr.Error())
			continue
		}
		result := provider.Collect(ch)
		if strings.TrimSpace(result.Content) == "" {
			// A hardcoded default may not be installed; validate it
			// against the live list once and retry with a real model.
			if models, mErr := p.Models(ctx); mErr == nil && len(models) > 0 {
				if picked := provider.PickModel(models, m); picked != m {
					m = picked
					if ch, gErr = p.Generate(ctx, provider.Request{Model: m, Messages: []provider.Message{
						{Role: "user", Content: prompt},
					}, MaxTokens: 700}); gErr == nil {
						result = provider.Collect(ch)
					}
				}
			}
		}
		if strings.TrimSpace(result.Content) == "" {
			reason := "provider " + id + " returned an empty answer"
			if result.Error != "" {
				reason += ": " + result.Error
			}
			reasons = append(reasons, reason)
			continue
		}
		return strings.TrimSpace(result.Content), p.ID(), m, nil
	}
	return "", "", "", fmt.Errorf("no provider answered the question: %s", strings.Join(reasons, "; "))
}
