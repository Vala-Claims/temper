package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/provider"
	"github.com/Vala-Claims/temper/internal/vcto"
)

// doctorReport is the single JSON document `temper doctor` emits. Every field
// comes from an existing read path; the command adds no probing logic of its
// own, so it cannot drift from what the TUI and sync already show.
type doctorReport struct {
	Providers  []doctorCandidate      `json:"providers"`
	Best       string                 `json:"best_provider,omitempty"`
	Selected   *doctorSelected        `json:"selected,omitempty"`
	Connectors []connectorStatusEntry `json:"connectors"`
	Ledger     doctorLedger           `json:"ledger"`
	GH         doctorGH               `json:"gh"`
	Fixes      []string               `json:"fixes,omitempty"`
	OK         bool                   `json:"ok"`
}

// doctorCandidate is the tagged projection of provider.Candidate; the source
// struct is untagged and its Go field names would leak into the JSON.
type doctorCandidate struct {
	ID     string `json:"id"`
	Type   string `json:"type,omitempty"`
	URL    string `json:"url,omitempty"`
	Usable bool   `json:"usable"`
	Reason string `json:"reason,omitempty"`
	Hint   string `json:"hint,omitempty"`
}

type doctorSelected struct {
	Agent    string `json:"agent,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

type doctorLedger struct {
	Path  string `json:"path"`
	Found bool   `json:"found"`
	Size  int64  `json:"bytes,omitempty"`
}

type doctorGH struct {
	Found   bool   `json:"found"`
	Version string `json:"version,omitempty"`
}

// errDoctorIncomplete ends the run with a non-zero exit once the JSON is on
// stdout, so a systemd unit or CI step can gate on `temper doctor`.
var errDoctorIncomplete = errors.New("doctor: fixes outstanding (see JSON above)")

func doctorCmd(cfgPath *string) *cobra.Command {
	var linearProfile string
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Report configuration, provider, connector, and tool readiness",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			loaded, err := config.Load(config.Flags{Config: *cfgPath})
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()

			status := provider.Discover(ctx, loaded.Config)
			cands := make([]doctorCandidate, 0, len(status.Candidates))
			for _, c := range status.Candidates {
				cands = append(cands, doctorCandidate{ID: c.ID, Type: c.Type, URL: c.URL, Usable: c.Usable, Reason: c.Reason, Hint: c.Hint})
			}
			rep := doctorReport{Providers: cands, Best: status.Best}
			if agent, prov, model := config.Selected(loaded.Config); agent != "" || prov != "" || model != "" {
				rep.Selected = &doctorSelected{Agent: agent, Provider: prov, Model: model}
			}

			// Connectors without a live handshake: Slack reads its keychain
			// entry, Linear reports the on-disk OAuth profile directory that
			// the mcp-remote bridge maintains. Both are pure file/keychain
			// reads, so doctor stays fast and never spawns npx.
			rep.Connectors = []connectorStatusEntry{
				slackConnectorEntry(ctx),
				doctorLinearEntry(linearProfile),
			}

			// Ledger: presence and size only; a missing file is not an error.
			rep.Ledger = doctorLedger{Path: vcto.DefaultLedgerPath}
			if info, err := os.Stat(vcto.DefaultLedgerPath); err == nil && !info.IsDir() {
				rep.Ledger.Found, rep.Ledger.Size = true, info.Size()
			}

			// gh backs every VCTO write path.
			if p, err := exec.LookPath("gh"); err == nil {
				rep.GH.Found = true
				if out, err := exec.CommandContext(ctx, p, "--version").Output(); err == nil {
					rep.GH.Version = firstLine(string(out))
				}
			}

			rep.Fixes = doctorFixes(status, rep)
			rep.OK = len(rep.Fixes) == 0

			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			if err := enc.Encode(rep); err != nil {
				return err
			}
			if !rep.OK {
				return errDoctorIncomplete
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&linearProfile, "linear-profile", "work", "Linear MCP OAuth profile to report")
	return cmd
}

// doctorLinearEntry reports the Linear connector from its OAuth profile
// directory (same layout as vcto.linearOAuthBridge: <UserConfigDir>/temper/
// linear-mcp/<profile>) without starting the bridge. A directory with cached
// token material counts as connected; the first live command still performs
// the full handshake.
func doctorLinearEntry(profile string) connectorStatusEntry {
	base, err := os.UserConfigDir()
	if err != nil {
		return connectorStatusEntry{Name: "linear", Connected: false, Reason: "no user config directory"}
	}
	dir := filepath.Join(base, "temper", "linear-mcp", profile)
	// mcp-remote keeps its OAuth material under <profile>/mcp-remote-v1/ as
	// <hash>_tokens.json; a plain *.json in the profile root also counts.
	for _, d := range []string{filepath.Join(dir, "mcp-remote-v1"), dir} {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if strings.HasSuffix(e.Name(), "_tokens.json") || strings.HasSuffix(e.Name(), ".json") {
				return connectorStatusEntry{Name: "linear", Connected: true, Credential: "profile=" + profile}
			}
		}
	}
	return connectorStatusEntry{Name: "linear", Connected: false, Reason: "profile " + profile + " has no cached token; run: temper vcto linear connect --profile " + profile}
}

// doctorFixes turns the existing per-item Reason/Hint strings into the
// operator's next step, deduplicated, in stable order. No new wording is
// invented: each fix is the string the underlying read already produced.
func doctorFixes(status provider.Status, rep doctorReport) []string {
	var fixes []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		fixes = append(fixes, s)
	}
	if len(status.Usable()) == 0 {
		for _, c := range status.Candidates {
			if c.Reason == "" {
				continue
			}
			fix := c.ID + ": " + c.Reason
			if !c.Usable && c.Hint != "" {
				fix += " — " + c.Hint
			}
			add(fix)
		}
	}
	for _, c := range rep.Connectors {
		if c.Connected {
			continue
		}
		if c.Reason != "" {
			add(c.Name + ": " + c.Reason)
		} else {
			add(c.Name + ": not connected")
		}
	}
	if !rep.GH.Found {
		add("gh: install the GitHub CLI (every vcto write path shells out to it)")
	}
	// Harnesses are cloud launchers, not local models — warn if none present, but don't fail doctor
	harnesses := []string{"omp", "opencode", "cursor", "Muse", "codex"}
	missing := 0
	for _, bin := range harnesses {
		if _, err := exec.LookPath(bin); err != nil {
			missing++
		}
	}
	if missing == len(harnesses) {
		add("harnesses: none found (omp/opencode/cursor/Muse/codex) — run deploy/install-harnesses.sh or temper vcto setup --install-harnesses (cloud models only)")
	}
	return fixes
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
