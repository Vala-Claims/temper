package reflex

import (
	"fmt"
	"sort"
	"strings"
)

// Summary caps keep the recovery injection bounded: the point is net context
// reduction, not a transcript dump. A full summary stays under ~2KB.
const (
	// SummaryMaxFamilies bounds distinct failing action families named.
	SummaryMaxFamilies = 5
	// SummaryMaxErrors bounds distinct error fingerprints named.
	SummaryMaxErrors = 3
	// SummaryMaxLen bounds the rendered summary in bytes.
	SummaryMaxLen = 2048
	// SummaryWindow bounds how far back the engine tails are scanned.
	SummaryWindow = 40
)

// AttemptSummary is the deterministic failed-attempt summary injected with a
// recovery prompt. It names what was tried, what failed, and what already
// ran — so the agent does not re-derive it from raw history or repeat a
// failed approach. Every field derives from observed events, never from a
// model.
type AttemptSummary struct {
	// Families names distinct repeated action families, most frequent first.
	Families []string
	// Errors names distinct recurring error fingerprints, most frequent first.
	Errors []string
	// Tried names recovery actions already attempted this run, ladder order.
	Tried []string
	// EvalFailRun counts consecutive evaluator failures on one fingerprint.
	EvalFailRun int
	// Empty reports whether the summary carries nothing (fresh run).
	Empty bool
}

// SummarizeAttempts builds the failed-attempt summary from the engine's
// normalized tails, the ladder's attempt ledger, and the evaluator verdict.
// attempts maps recovery action -> times tried. The window bounds tail
// scanning; family/error lists are frequency-ordered and count-capped.
func SummarizeAttempts(actions, errors []string, attempts map[string]int, ladderOrder []string, evalFailRun int) AttemptSummary {
	fams := topCounts(actions, SummaryMaxFamilies)
	errs := topCounts(errors, SummaryMaxErrors)
	tried := make([]string, 0, len(attempts))
	for _, step := range ladderOrder {
		if attempts[step] > 0 {
			tried = append(tried, step)
		}
	}
	return AttemptSummary{
		Families:    fams,
		Errors:      errs,
		Tried:       tried,
		EvalFailRun: evalFailRun,
		Empty:       len(fams) == 0 && len(errs) == 0 && len(tried) == 0 && evalFailRun == 0,
	}
}

// Render turns the summary into the bounded injection paragraph. Empty
// summaries render ""; callers append only non-empty renders so fresh runs
// keep the current prompt shape.
func (s AttemptSummary) Render() string {
	if s.Empty {
		return ""
	}
	var b strings.Builder
	b.WriteString(" Failed attempts so far, do not repeat them:")
	if len(s.Families) > 0 {
		fmt.Fprintf(&b, " tried %s", strings.Join(quoted(s.Families), ", "))
	}
	if len(s.Errors) > 0 {
		fmt.Fprintf(&b, "; failing with %s", strings.Join(quoted(s.Errors), ", "))
	}
	if s.EvalFailRun > 1 {
		fmt.Fprintf(&b, "; evaluator failed %d times in a row on the same check", s.EvalFailRun)
	}
	if len(s.Tried) > 0 {
		fmt.Fprintf(&b, ". Recovery already tried: %s", strings.Join(s.Tried, ", "))
	}
	out := b.String()
	if len(out) > SummaryMaxLen {
		out = out[:SummaryMaxLen]
	}
	return out
}

// tail returns the last n items, guarding the unbounded engine histories.
func tail(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return items[len(items)-n:]
}

// topCounts orders distinct non-empty items by descending frequency, capped
// at max. Ties break alphabetically for determinism.
func topCounts(items []string, max int) []string {
	counts := map[string]int{}
	for _, it := range items {
		if strings.TrimSpace(it) != "" {
			counts[it]++
		}
	}
	type kv struct {
		k string
		n int
	}
	ordered := make([]kv, 0, len(counts))
	for k, n := range counts {
		ordered = append(ordered, kv{k, n})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].n != ordered[j].n {
			return ordered[i].n > ordered[j].n
		}
		return ordered[i].k < ordered[j].k
	})
	out := make([]string, 0, max)
	for _, kv := range ordered {
		if len(out) >= max {
			break
		}
		out = append(out, fmt.Sprintf("%s x%d", kv.k, kv.n))
	}
	return out
}

func quoted(items []string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, `"`+it+`"`)
	}
	return out
}
