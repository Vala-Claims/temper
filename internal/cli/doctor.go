package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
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
	Services   []doctorService        `json:"services,omitempty"`
	Policies   []doctorPolicy         `json:"policies,omitempty"`
	Workers    *doctorWorkers         `json:"workers,omitempty"`
	Evaluator  *doctorEvaluator       `json:"evaluator,omitempty"`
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

// doctorEvaluator reports whether a run finish can be verified at all.
// Suggestion is a recognised-but-unrun command for the workspace.
type doctorEvaluator struct {
	Test       string `json:"test,omitempty"`
	Compile    string `json:"compile,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
	Configured bool   `json:"configured"`
}

type doctorLedger struct {
	Path  string `json:"path"`
	Found bool   `json:"found"`
	Size  int64  `json:"bytes,omitempty"`
}

type doctorGH struct {
	Found   bool   `json:"found"`
	Version string `json:"version,omitempty"`
	TooOld  bool   `json:"too_old,omitempty"`
}

// doctorService is one systemd user unit Temper's unattended automation
// expects to be active. State is the ActiveState value, "missing" when the
// unit is not installed, or "unsupported" off Linux.
type doctorService struct {
	Unit  string `json:"unit"`
	State string `json:"state"`
}

// doctorPolicy reports one VCTO policy file under the vcto config dir.
type doctorPolicy struct {
	Name          string `json:"name"`
	Found         bool   `json:"found"`
	Valid         bool   `json:"valid,omitempty"`
	Error         string `json:"error,omitempty"`
	MaxConcurrent int    `json:"max_concurrent,omitempty"`
}

// doctorWorkers summarizes the stored worker inventory without probing:
// Ready counts workers whose last health observation is still within its
// validity window.
type doctorWorkers struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
	Ready int    `json:"ready"`
	Error string `json:"error,omitempty"`
}

// ghMinVersion is the oldest gh whose `pr view --json ... --paginate
// --slurp` output the PR automation can parse (VAL-5083 era incident: an
// older gh on the runner silently produced empty decisions).
const ghMinMajor, ghMinMinor = 2, 47

// doctorUnits are the systemd user units expected active wherever the VCTO
// automation is installed; templates live in deploy/systemd/.
var doctorUnits = []string{
	"temper-conductor.timer",
	"temper-pr-dispatch.path",
	"temper-pr-review.path",
	"temper-pr-watch.service",
	"temper-pr-merge.timer",
	"temper-pr-comment-fix.timer",
	"temper-pr-fix.timer",
	"temper-triage.timer",
	"temper-worker-health.timer",
}

// doctorPolicyFiles are the policy files VCTO services read from the vcto
// config directory.
var doctorPolicyFiles = []string{
	"workers.json",
	"pr-review-policy.json",
	"pr-merge.json",
	"pr-fix.json",
	"pr-comment-fix.json",
}

// errDoctorIncomplete ends the run with a non-zero exit once the JSON is on
// stdout, so a systemd unit or CI step can gate on `temper doctor`.
var errDoctorIncomplete = errors.New("doctor: fixes outstanding (see JSON above)")

func doctorCmd(cfgPath *string) *cobra.Command {
	var linearProfile, vctoDir string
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

			rep.Evaluator = &doctorEvaluator{
				Test:       loaded.Config.Evaluator.Test,
				Compile:    loaded.Config.Evaluator.Compile,
				Configured: strings.TrimSpace(loaded.Config.Evaluator.Test) != "" || strings.TrimSpace(loaded.Config.Evaluator.Compile) != "",
			}
			if !rep.Evaluator.Configured {
				if root, rerr := loaded.Config.WorkspaceRoot(); rerr == nil {
					rep.Evaluator.Suggestion = evaluatorSuggestion(root)
				}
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
					rep.GH.TooOld = ghVersionTooOld(rep.GH.Version)
				}
			}

			// VCTO automation surface: services, policies, worker inventory.
			// Reported (and gated) only where VCTO is installed — a ledger or
			// any policy file present — so plain agent use stays unaffected.
			dir := vctoDir
			if dir == "" {
				if base, berr := os.UserConfigDir(); berr == nil {
					dir = filepath.Join(base, "temper", "vcto")
				}
			}
			rep.Policies = doctorPolicies(dir)
			rep.Workers = summarizeDoctorWorkers(dir, time.Now())
			if vctoInstalled(rep) {
				rep.Services = doctorServices(ctx)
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
	cmd.Flags().StringVar(&vctoDir, "vcto-dir", "", "VCTO config directory (default: <user-config>/temper/vcto)")
	return cmd
}

// vctoInstalled reports whether the VCTO automation surface exists on this
// host: a ledger file or any policy/inventory file under the vcto dir.
func vctoInstalled(rep doctorReport) bool {
	if rep.Ledger.Found || rep.Workers != nil {
		return true
	}
	for _, p := range rep.Policies {
		if p.Found {
			return true
		}
	}
	return false
}

// doctorPolicies stats and JSON-validates each known policy file. Missing
// files are reported, not fatal; invalid JSON is a fix.
func doctorPolicies(dir string) []doctorPolicy {
	if dir == "" {
		return nil
	}
	out := make([]doctorPolicy, 0, len(doctorPolicyFiles))
	for _, name := range doctorPolicyFiles {
		p := doctorPolicy{Name: name}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			out = append(out, p)
			continue
		}
		p.Found = true
		var doc map[string]any
		if jerr := json.Unmarshal(data, &doc); jerr != nil {
			p.Error = jerr.Error()
		} else {
			p.Valid = true
			if mc, ok := doc["max_concurrent"].(float64); ok {
				p.MaxConcurrent = int(mc)
			}
		}
		out = append(out, p)
	}
	return out
}

// doctorWorkers reads the stored inventory (no probing) and counts workers
// whose health observation is still inside its validity window.
func summarizeDoctorWorkers(dir string, now time.Time) *doctorWorkers {
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, "workers.json")
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	w := &doctorWorkers{Path: path}
	workers, err := vcto.ReadWorkerInventory(f)
	if err != nil {
		w.Error = err.Error()
		return w
	}
	w.Count = len(workers)
	for _, wk := range workers {
		if wk.Health != "ready" || wk.ObservedAt.IsZero() || wk.ValidForSeconds <= 0 {
			continue
		}
		if now.Before(wk.ObservedAt.Add(time.Duration(wk.ValidForSeconds) * time.Second)) {
			w.Ready++
		}
	}
	return w
}

// doctorServices queries each expected unit's ActiveState. Off Linux the
// units cannot exist, so every entry reports "unsupported" and no fix is
// raised for it.
func doctorServices(ctx context.Context) []doctorService {
	out := make([]doctorService, 0, len(doctorUnits))
	for _, unit := range doctorUnits {
		s := doctorService{Unit: unit, State: "unsupported"}
		if runtime.GOOS == "linux" {
			s.State = unitActiveState(ctx, unit)
		}
		out = append(out, s)
	}
	return out
}

func unitActiveState(ctx context.Context, unit string) string {
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", unit,
		"--property=LoadState,ActiveState").Output()
	if err != nil {
		return "missing"
	}
	state := ""
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "LoadState=not-found"):
			return "missing"
		case strings.HasPrefix(line, "ActiveState="):
			state = strings.TrimPrefix(line, "ActiveState=")
		}
	}
	if state == "" {
		return "missing"
	}
	return state
}

// parseGHVersion extracts major/minor/patch from the first `gh version` line
// ("gh version 2.108.0 (2026-01-01)"). ok is false when no dotted numeric
// token is present.
func parseGHVersion(first string) (major, minor, patch int, ok bool) {
	for _, tok := range strings.Fields(first) {
		parts := strings.Split(tok, ".")
		if len(parts) < 2 {
			continue
		}
		nums := make([]int, 3)
		good := true
		for i := 0; i < 3 && i < len(parts); i++ {
			n, err := strconv.Atoi(strings.TrimRight(parts[i], "-+._abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"))
			if err != nil {
				good = false
				break
			}
			nums[i] = n
		}
		if good {
			return nums[0], nums[1], nums[2], true
		}
	}
	return 0, 0, 0, false
}

func ghVersionTooOld(first string) bool {
	major, minor, _, ok := parseGHVersion(first)
	if !ok {
		return true
	}
	return major < ghMinMajor || (major == ghMinMajor && minor < ghMinMinor)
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
	} else if rep.GH.TooOld {
		add("gh: " + rep.GH.Version + " is older than the required 2.47.0 (--paginate/--slurp parsing); upgrade gh")
	}
	for _, s := range rep.Services {
		// Only missing/failed are fixes: inactive is normal for oneshot
		// services between runs and transient for timers, so it is reported
		// in the JSON but never fails doctor.
		if s.State != "missing" && s.State != "failed" {
			continue
		}
		add("service " + s.Unit + ": " + s.State + " — install/enable the unit from deploy/systemd (see docs/TRIAGE_SWEEP.md)")
	}
	for _, p := range rep.Policies {
		if p.Found && !p.Valid {
			add("policy " + p.Name + ": invalid JSON (" + p.Error + ")")
		}
	}
	if rep.Workers != nil {
		if rep.Workers.Error != "" {
			add("workers: cannot read inventory (" + rep.Workers.Error + ")")
		} else if rep.Workers.Count > 0 && rep.Workers.Ready == 0 {
			add("workers: no ready worker inside its validity window — run: temper vcto workers health")
		}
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
	if rep.Evaluator != nil && !rep.Evaluator.Configured {
		if rep.Evaluator.Suggestion != "" {
			add("evaluator: no test or compile command configured — finishes are unverified; set evaluator.test: " + strconv.Quote(rep.Evaluator.Suggestion))
		} else {
			add("evaluator: no test or compile command configured — finishes are unverified")
		}
	}
	return fixes
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
