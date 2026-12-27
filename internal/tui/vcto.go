package tui

import (
	"context"
	"fmt"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

// vctoState is the cached projection rendered by the VCTO pane. It is read
// from the shared SQLite ledger, never from the run hub, so it survives the
// run that produced it.
type vctoState struct {
	path        string
	repos       []string
	teams       []string
	facts       vcto.AskFacts
	caveats     []string
	loaded      bool
	err         string
	answer      string
	answerProv  string
	answerModel string
	asking      bool
}

type vctoFactsMsg struct {
	facts   vcto.AskFacts
	caveats []string
	err     error
}

type vctoAnswerMsg struct {
	answer, provider, model string
	err                     error
}

// loadVCTOFacts reads the cached observation for the enrolled scope. It is a
// pure read; the ledger is opened read-mostly and closed before returning.
func (m Model) loadVCTOFacts() tea.Cmd {
	path, cfg := m.vcto.ledgerPath(), m.vctoCfg
	repos, teams := m.vcto.repos, m.vcto.teams
	return func() tea.Msg {
		ledger, err := vcto.OpenLedger(context.Background(), path)
		if err != nil {
			return vctoFactsMsg{err: err}
		}
		defer ledger.Close()
		scope, err := vcto.Enroll(repos, teams)
		if err != nil {
			return vctoFactsMsg{err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		facts, caveats, err := vcto.GatherAskFacts(ctx, ledger, scope, time.Now())
		_ = cfg
		return vctoFactsMsg{facts: facts, caveats: caveats, err: err}
	}
}

// askVCTO answers one operator question over the cached facts. It never
// executes a command: a change intent is answered with the named CLI verb.
func (m Model) askVCTO(question string) tea.Cmd {
	path, cfg := m.vcto.ledgerPath(), m.vctoCfg
	repos, teams := m.vcto.repos, m.vcto.teams
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		ledger, err := vcto.OpenLedger(ctx, path)
		if err != nil {
			return vctoAnswerMsg{err: err}
		}
		defer ledger.Close()
		scope, err := vcto.Enroll(repos, teams)
		if err != nil {
			return vctoAnswerMsg{err: err}
		}
		facts, caveats, err := vcto.GatherAskFacts(ctx, ledger, scope, time.Now())
		if err != nil {
			return vctoAnswerMsg{err: err}
		}
		answer, prov, model, err := vcto.AskCompletion(ctx, cfg, "", "", question, facts, caveats, nil)
		return vctoAnswerMsg{answer: answer, provider: prov, model: model, err: err}
	}
}

func (s vctoState) ledgerPath() string {
	if s.path == "" {
		return ".temper/vcto.db"
	}
	return s.path
}

// renderVCTO draws the cached snapshot plus the last answer, if any.
func renderVCTO(s vctoState, width int) string {
	var b string
	if !s.loaded && s.err == "" && !s.asking {
		return "  (no observation yet — press : to sync)"
	}
	if s.err != "" {
		return dimStyle.Render("  vcto: " + s.err)
	}
	f := s.facts
	b += fmt.Sprintf("  repository   %s\n", nz(f.Repo, "-"))
	b += fmt.Sprintf("  backlog      %d  (review %d · progress %d)\n", f.Backlog, f.InReview, f.InProgress)
	b += fmt.Sprintf("  open PRs     %d\n", f.OpenPRs)
	b += fmt.Sprintf("  done / 24h   %d\n", f.Completed24h)
	if len(f.Paused) > 0 {
		b += fmt.Sprintf("  pauses       %d active\n", len(f.Paused))
	}
	if len(f.HeldClaims) > 0 {
		b += fmt.Sprintf("  held claims  %d\n", len(f.HeldClaims))
	}
	if len(f.RecentMerges) > 0 {
		b += "  recent merges\n"
		for i, mg := range f.RecentMerges {
			if i >= 5 {
				break
			}
			b += fmt.Sprintf("    %s#%d  %s\n", mg.Repo, mg.PR, mg.At.Format("Jan 2 15:04"))
		}
	}
	if !f.LinearFresh {
		b += dimStyle.Render("  linear: stale\n")
	}
	b += dimStyle.Render("  observed     " + f.GeneratedAt.Format(time.RFC3339) + "\n")
	for _, c := range s.caveats {
		b += dimStyle.Render("  ! " + c + "\n")
	}
	if s.asking {
		b += "\n  " + dimStyle.Render("asking…")
		return b
	}
	if s.answer != "" {
		b += "\n  " + headerStyle.Render("answer") + "\n"
		b += wrapIndent(s.answer, width, "  ")
		b += dimStyle.Render("\n  — " + nz(s.answerProv, "?") + "/" + nz(s.answerModel, "?"))
	}
	return b
}

func wrapIndent(text string, width int, prefix string) string {
	if width < 20 {
		width = 60
	}
	inner := width - len(prefix)
	if inner < 10 {
		inner = 10
	}
	var out string
	for _, para := range splitLines(text) {
		if para == "" {
			out += "\n"
			continue
		}
		line := prefix
		for _, word := range splitWords(para) {
			if len(line)+len(word) > inner && line != prefix {
				out += line + "\n"
				line = prefix
			}
			if line == prefix {
				line += word
			} else {
				line += " " + word
			}
		}
		if line != prefix {
			out += line + "\n"
		}
	}
	return out
}

func splitLines(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == '\n' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	out = append(out, cur)
	return out
}

func splitWords(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ' ' || r == '\t' {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

var _ = viewport.Model{}
var _ = config.Config{}
var _ tea.Model
