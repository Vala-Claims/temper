package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/debuglog"
	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/provider"
	"github.com/Vala-Claims/temper/internal/reflex"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/tui"
	"github.com/Vala-Claims/temper/internal/vcto"
	"github.com/spf13/cobra"
)

const Version = "0.12.2"

func Execute() {
	vcto.AugmentProcessPATH()
	if err := root().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func root() *cobra.Command {
	var (
		plain   bool
		debug   bool
		cfgPath string
		agent   string
		prov    string
		model   string
		session string
		branch  string
		base    string
	)
	cmd := &cobra.Command{
		Use:           "temper",
		Short:         "Adaptive control plane for coding agents",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return doRun(cmd.Context(), args, config.Flags{
				Plain: plain, Debug: debug, Config: cfgPath, Agent: agent, Provider: prov, Model: model, Session: session, Branch: branch, Base: base,
			})
		},
	}
	cmd.PersistentFlags().BoolVar(&plain, "plain", false, "log events to stdout (no TUI)")
	cmd.PersistentFlags().BoolVar(&debug, "debug", false, "verbose slog to stderr and .temper/debug.log")
	cmd.PersistentFlags().StringVar(&cfgPath, "config", "", "config file")
	cmd.PersistentFlags().StringVar(&agent, "agent", "", "agent id")
	cmd.PersistentFlags().StringVar(&prov, "provider", "", "provider id")
	cmd.PersistentFlags().StringVar(&model, "model", "", "model id")
	cmd.PersistentFlags().StringVar(&session, "session", "", "attach a harness session id, or all")
	cmd.PersistentFlags().StringVar(&branch, "branch", "", "task branch (default: temper/<run-id>)")
	cmd.PersistentFlags().StringVar(&base, "base", "", "fork new task branches from here (default: repo default)")

	cmd.AddCommand(runCmd(&plain, &debug, &cfgPath, &agent, &prov, &model, &session, &branch, &base))
	cmd.AddCommand(debugCmd(&plain, &debug, &cfgPath, &agent, &prov, &model, &session, &branch, &base))
	cmd.AddCommand(continueCmd(&plain, &debug, &cfgPath))
	cmd.AddCommand(inspectCmd(&plain, &cfgPath))
	cmd.AddCommand(configCmd(&cfgPath))
	cmd.AddCommand(prCmd(&cfgPath))
	cmd.AddCommand(archiveCmd(&cfgPath))
	cmd.AddCommand(restoreCmd(&cfgPath))
	cmd.AddCommand(deleteCmd(&cfgPath))
	cmd.AddCommand(workspaceCmd(&cfgPath))
	cmd.AddCommand(versionCmd())
	cmd.AddCommand(doctorCmd(&cfgPath))
	cmd.AddCommand(initCmd(&cfgPath))
	cmd.AddCommand(vctoCmd())
	return cmd
}

func runCmd(plain, debug *bool, cfgPath, agent, prov, model, session, branch, base *string) *cobra.Command {
	return &cobra.Command{
		Use:   "run [goal]",
		Short: "Execute a supervised coding run",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return doRun(cmd.Context(), args, config.Flags{
				Plain: *plain, Debug: *debug, Config: *cfgPath, Agent: *agent, Provider: *prov, Model: *model, Session: *session, Branch: *branch, Base: *base,
			})
		},
	}
}

func debugCmd(plain, debug *bool, cfgPath, agent, prov, model, session, branch, base *string) *cobra.Command {
	return &cobra.Command{
		Use:   "debug [goal]",
		Short: "Same as temper, with verbose debug logging",
		Long:  "Enable verbose slog (routing, tools, reflex, judge, state). TUI stays; logs go to .temper/debug.log. With --plain, logs also go to stderr. Same as TEMPER_DEBUG=1 or --debug.",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return doRun(cmd.Context(), args, config.Flags{
				Plain: *plain, Debug: true, Config: *cfgPath, Agent: *agent, Provider: *prov, Model: *model, Session: *session, Branch: *branch, Base: *base,
			})
		},
	}
}

func continueCmd(plain, debug *bool, cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "continue <run-id>",
		Short: "Resume a non-terminal Temper run after restart",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			loaded, err := config.Load(config.Flags{Plain: *plain, Debug: *debug, Config: *cfgPath})
			if err != nil {
				return err
			}
			root, err := loaded.Config.WorkspaceRoot()
			if err != nil {
				return err
			}
			if *debug || os.Getenv("TEMPER_DEBUG") != "" {
				_, _ = debuglog.Setup(root, true)
			}
			mgr, err := run.Open(loaded.Config, root)
			if err != nil {
				return err
			}
			defer mgr.Close()
			runCtx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			if *plain || !isTTY() {
				go printLive(runCtx, mgr)
				r, err := mgr.Continue(runCtx, args[0])
				if err != nil {
					return err
				}
				fmt.Fprintf(os.Stdout, "continued %s state=%s agent=%s verified=%v\n", r.ID, r.State, r.Agent, r.Verified)
				return nil
			}
			go func() {
				_, _ = mgr.Continue(runCtx, args[0])
			}()
			vLedger, vRepos, vTeams := vctoTUIOptions(loaded)
			return tui.Run(tui.Options{
				Hub: mgr.Hub, Cancel: cancel, Config: loaded.Config,
				VCTOLedger: vLedger, VCTORepos: vRepos, VCTOTeams: vTeams,
				OnFollow: func(text string) {
					go func() { _ = mgr.EnqueuePrompt(runCtx, text) }()
				},
				OnDraft: func(text string) { mgr.SaveDraft(runCtx, text) },
				OnMode:  mgr.ToggleReflexMode, OnApprove: mgr.ApproveRecovery,
			})
		},
	}
}

func inspectCmd(plain *bool, cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "inspect <run-id>",
		Short: "Inspect a run event stream",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			loaded, err := config.Load(config.Flags{Plain: *plain, Config: *cfgPath})
			if err != nil {
				return err
			}
			root, err := loaded.Config.WorkspaceRoot()
			if err != nil {
				return err
			}
			mgr, err := run.Open(loaded.Config, root)
			if err != nil {
				return err
			}
			defer mgr.Close()
			r, evs, err := mgr.Load(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			mgr.Hydrate(r, evs)
			if *plain || !isTTY() {
				snap := mgr.Hub.Get()
				if r.State == run.StateCompleted {
					fmt.Fprintf(os.Stdout, "%s state=%s verified=%v\n", r.ID, r.State, snap.Verified)
				}
				if snap.BudgetMax > 0 || snap.BudgetUsed > 0 || snap.CostEstimate {
					fmt.Fprintf(os.Stdout, "cost=%.4f budget=%.2f%s\n", snap.BudgetUsed, snap.BudgetMax, map[bool]string{true: " (estimate)", false: ""}[snap.CostEstimate])
				}
				printRecoveryStats(os.Stdout, evs)
				printJudgeStats(os.Stdout, evs)
				printEvents(os.Stdout, evs)
				return nil
			}
			iLedger, iRepos, iTeams := vctoTUIOptions(loaded)
			return tui.Run(tui.Options{Hub: mgr.Hub, Inspect: true, Config: loaded.Config, VCTOLedger: iLedger, VCTORepos: iRepos, VCTOTeams: iTeams})
		},
	}
}

func configCmd(cfgPath *string) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Show configuration"}
	cmd.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Print merged config and sources",
		RunE: func(*cobra.Command, []string) error {
			loaded, err := config.Load(config.Flags{Config: *cfgPath})
			if err != nil {
				return err
			}
			y, err := config.Redact(loaded.Config).YAML()
			if err != nil {
				return err
			}
			fmt.Print(y)
			fmt.Println("# sources")
			for k, v := range loaded.Sources {
				fmt.Printf("# %s: %s\n", k, v)
			}
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "path",
		Short: "Print loaded config files",
		RunE: func(*cobra.Command, []string) error {
			loaded, err := config.Load(config.Flags{Config: *cfgPath})
			if err != nil {
				return err
			}
			if len(loaded.Files) == 0 {
				fmt.Println("(defaults only)")
				return nil
			}
			for _, f := range loaded.Files {
				abs, err := filepath.Abs(f)
				if err != nil {
					fmt.Println(f)
					continue
				}
				fmt.Println(abs)
			}
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "models",
		Short: "Print the unified model catalog as JSON",
		RunE: func(cmd *cobra.Command, _ []string) error {
			loaded, err := config.Load(config.Flags{Config: *cfgPath})
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			st := provider.Discover(ctx, loaded.Config)
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(provider.Catalog(ctx, loaded.Config, st))
		},
	})
	return cmd
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version",
		RunE: func(*cobra.Command, []string) error {
			fmt.Println("temper", Version)
			return nil
		},
	}
}

// evaluatorSuggestion returns a test command for a recognised project type
// when no evaluator is configured. It never runs the command: the operator
// opts in by setting evaluator.test/compile. Empty when unrecognised.
func evaluatorSuggestion(root string) string {
	switch {
	case fileExists(filepath.Join(root, "go.mod")):
		return "go test ./..."
	case fileExists(filepath.Join(root, "Cargo.toml")):
		return "cargo test"
	case fileExists(filepath.Join(root, "package.json")):
		return "npm test"
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// warnNoEvaluator prints one line to stderr when a run starts with no
// configured evaluator, so a finish is unverified by construction.
func warnNoEvaluator(cfg config.Config, root string) {
	if strings.TrimSpace(cfg.Evaluator.Test) != "" || strings.TrimSpace(cfg.Evaluator.Compile) != "" {
		return
	}
	msg := "warning: no evaluator configured — a finish will be unverified"
	if sug := evaluatorSuggestion(root); sug != "" {
		msg += fmt.Sprintf(" (suggested: set evaluator.test: %q)", sug)
	}
	fmt.Fprintln(os.Stderr, msg)
}

func doRun(ctx context.Context, args []string, flags config.Flags) error {
	loaded, err := config.Load(flags)
	if err != nil {
		return err
	}
	agentID, goal, err := splitAgentArgs(args, loaded.Config, flags.Agent)
	if err != nil {
		return err
	}
	if agentID != "" {
		flags.Agent = agentID
	}
	root, err := loaded.Config.WorkspaceRoot()
	if err != nil {
		return err
	}
	plain := flags.Plain || !isTTY()
	if debuglog.Requested(flags.Debug) {
		log, err := debuglog.Setup(config.DataDir(root), !plain)
		if err != nil {
			return err
		}
		log.Debug("debug enabled", "plain", plain, "log", filepath.Join(config.DataDir(root), "debug.log"))
	}
	catalog := provider.Discover(ctx, loaded.Config)
	if debuglog.Requested(flags.Debug) {
		for _, c := range catalog.Candidates {
			slog.Debug("provider.probe", "id", c.ID, "usable", c.Usable, "reason", c.Reason)
		}
	}
	mgr, err := run.Open(loaded.Config, root)
	if err != nil {
		return err
	}
	mgr.ConfigFiles = loaded.Files
	defer mgr.Close()
	warnNoEvaluator(loaded.Config, root)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	listModels := func(id string) ([]string, error) {
		cctx, done := context.WithTimeout(context.Background(), 8*time.Second)
		defer done()
		return provider.ModelNames(cctx, loaded.Config, id)
	}

	if plain {
		if agent.IsExternalCfg(flags.Agent, loaded.Config) {
			switch agent.TypeOf(flags.Agent) {
			case "cursor":
				fmt.Fprintf(os.Stdout, "watching Cursor IDE transcripts for %s via cursor-connect (unofficial; not affiliated with Cursor)\n", root)
				if strings.TrimSpace(goal) != "" {
					fmt.Fprintf(os.Stdout, "  inject (turn boundary / stop hook): %q\n", goal)
				}
			case "opencode":
				fmt.Fprintf(os.Stdout, "open a terminal in %s and run:\n  opencode", root)
				if strings.TrimSpace(goal) != "" {
					fmt.Fprintf(os.Stdout, " --prompt %q", goal)
				}
				fmt.Fprintln(os.Stdout)
			case "muse":
				fmt.Fprintf(os.Stdout, "open a terminal in %s and run:\n  muse", root)
				if strings.TrimSpace(goal) != "" {
					fmt.Fprintf(os.Stdout, " %q", goal)
				}
				fmt.Fprintln(os.Stdout)
			case "goose":
				fmt.Fprintf(os.Stdout, "open a terminal in %s and run:\n  goose session", root)
				if strings.TrimSpace(goal) != "" {
					fmt.Fprintf(os.Stdout, "  # or: goose run --interactive --text %q", goal)
				}
				fmt.Fprintln(os.Stdout)
			case "claude-code":
				fmt.Fprintf(os.Stdout, "open a terminal in %s and run:\n  claude", root)
				if strings.TrimSpace(goal) != "" {
					fmt.Fprintf(os.Stdout, " %q", goal)
				}
				fmt.Fprintln(os.Stdout)
			case "codex":
				fmt.Fprintf(os.Stdout, "open a terminal in %s and run:\n  codex", root)
				if strings.TrimSpace(goal) != "" {
					fmt.Fprintf(os.Stdout, " %q", goal)
				}
				fmt.Fprintln(os.Stdout)
			default:
				if spec, ok := agent.ExecSpec(flags.Agent, loaded.Config); ok {
					_, sess, _ := parseCursorSession(flags.Session)
					cmd := spec.Command
					if strings.TrimSpace(cmd) == "" {
						cmd = flags.Agent
					}
					argv := agent.RenderExecCommand(spec, cmd, goal, sess, flags.Model, root)
					fmt.Fprintf(os.Stdout, "open a terminal in %s and run:\n  %s\n", root, strings.Join(argv, " "))
					break
				}
				fmt.Fprintf(os.Stdout, "open a terminal and run:\n  hermes --tui --in %s --source temper\n", root)
				if strings.TrimSpace(goal) != "" {
					fmt.Fprintf(os.Stdout, "  (seed) hermes chat --tui --in %s --source temper -q %q\n", root, goal)
				}
			}
			go printLive(runCtx, mgr)
			_, sess, all := parseCursorSession(flags.Session)
			opts := run.Options{
				Goal: goal, Root: root, Agent: flags.Agent, Plain: true, SkipSpawn: true,
				CursorSession: sess, CursorAttachAll: all,
				Branch: flags.Branch, BaseBranch: flags.Base,
			}
			if all && agent.TypeOf(flags.Agent) != "cursor" {
				picks, _ := agent.LiveSessionPicks(runCtx, agent.TypeOf(flags.Agent))
				opts.AttachTargets = picks
				opts.CursorAttachAll = false
				opts.CursorSession = ""
			} else if sess != "" && !all && (agent.TypeOf(flags.Agent) == "hermes" || agent.TypeOf(flags.Agent) == "opencode" || agent.TypeOf(flags.Agent) == "muse" || agent.TypeOf(flags.Agent) == "goose" || agent.TypeOf(flags.Agent) == "claude-code" || agent.TypeOf(flags.Agent) == "codex") {
				opts.AttachTargets = []agent.SessionPick{{
					Agent: agent.TypeOf(flags.Agent), SessionID: sess,
				}}
			}
			_, err := mgr.Execute(runCtx, opts)
			return err
		}
		printDiscovery(os.Stdout, catalog)
		if strings.TrimSpace(goal) == "" {
			return fmt.Errorf("goal required with --plain")
		}
		if flags.Model == "" {
			return fmt.Errorf("model required with --plain (no picker)")
		}
		prov := flags.Provider
		if prov == "" {
			if c, ok := catalog.BestCandidate(); ok {
				prov = c.ID
			}
		}
		if prov == "" {
			if flags.Provider == "" && flags.Model == "" {
				return fmt.Errorf("no usable providers; set OLLAMA_API_KEY, start ollama, or pass --provider and --model")
			}
			return fmt.Errorf("no usable providers; pass --provider")
		}
		go printLive(runCtx, mgr)
		_, err := mgr.Execute(runCtx, run.Options{
			Goal: goal, Root: root, Agent: flags.Agent, Provider: prov, Model: flags.Model, Plain: true,
			Branch: flags.Branch, BaseBranch: flags.Base,
		})
		return err
	}

	start := func(g, prov, model string, attach tui.AttachSpec) {
		go func() {
			agentID := attach.Agent
			if agentID == "" {
				agentID = flags.Agent
			}
			opts := run.Options{
				Goal:       g,
				Root:       root,
				Agent:      agentID,
				Provider:   prov,
				Model:      model,
				Plain:      false,
				Branch:     flags.Branch,
				BaseBranch: flags.Base,
			}
			switch {
			case attach.Native:
				opts.Agent = ""
			case len(attach.Targets) > 0:
				opts.AttachTargets = attach.Targets
				opts.SkipSpawn = true
				if opts.Agent == "" {
					opts.Agent = attach.Targets[0].Agent
				}
			case attach.Spawn:
				opts.SkipSpawn = false
			default:
				_, sess, all := parseCursorSession(flags.Session)
				opts.CursorSession = sess
				opts.CursorAttachAll = all
			}
			_, _ = mgr.Execute(runCtx, opts)
		}()
	}
	follow := func(text string) {
		go func() {
			if err := mgr.EnqueuePrompt(runCtx, text); err != nil {
				_, _ = mgr.Followup(runCtx, text)
			}
		}()
	}

	_, sess, all := parseCursorSession(flags.Session)
	cursorSess := sess
	if all {
		cursorSess = "*"
	}
	rLedger, rRepos, rTeams := vctoTUIOptions(loaded)
	return tui.Run(tui.Options{
		Goal:       goal,
		Agent:      flags.Agent,
		Provider:   flags.Provider,
		Model:      flags.Model,
		Config:     loaded.Config,
		Hub:        mgr.Hub,
		Cancel:     cancel,
		OnStart:    start,
		OnFollow:   follow,
		OnDraft:    func(text string) { mgr.SaveDraft(runCtx, text) },
		OnMode:     mgr.ToggleReflexMode,
		OnApprove:  mgr.ApproveRecovery,
		Catalog:    catalog,
		ListModels: listModels,
		ListSessions: func(filter string) ([]agent.SessionPick, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			return agent.LiveSessionPicks(ctx, filter)
		},
		CursorSess: cursorSess,
		CursorWS:   "",
		VCTOLedger: rLedger, VCTORepos: rRepos, VCTOTeams: rTeams,
	})
}

func parseCursorSession(raw string) (workspace, session string, all bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}
	if s == "*" || strings.EqualFold(s, "all") {
		return "", "", true
	}
	return "", s, false
}

func printDiscovery(w io.Writer, st provider.Status) {
	fmt.Fprintln(w, "providers:")
	if len(st.Candidates) == 0 {
		fmt.Fprintln(w, "  (none)")
		return
	}
	for _, c := range st.Candidates {
		state := "no"
		if c.Usable {
			state = "usable"
		}
		src := c.Reason
		if c.KeySource != "" {
			src = src + " (" + c.KeySource + ")"
		}
		fmt.Fprintf(w, "  %-14s  %-7s  %s\n", c.ID, state, src)
	}
	if st.Best != "" {
		fmt.Fprintf(w, "preferred: %s\n", st.Best)
	}
}

func printLive(ctx context.Context, mgr *run.Manager) {
	seen := 0
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			snap := mgr.Hub.Get()
			if len(snap.Events) > seen {
				printEvents(os.Stdout, snap.Events[seen:])
				seen = len(snap.Events)
			}
			if snap.Done {
				return
			}
		}
	}
}

func printEvents(w io.Writer, evs []event.Event) {
	for _, ev := range evs {
		fmt.Fprintf(w, "%d  %s  %s\n", ev.Sequence, ev.Type, compactJSON(ev.Data))
	}
}

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	s := strings.TrimSpace(string(raw))
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

func isTTY() bool {
	st, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

func printRecoveryStats(w io.Writer, evs []event.Event) {
	stats := &reflex.RecoveryStats{}
	for _, ev := range evs {
		if ev.Type != event.RecoveryOutcome {
			continue
		}
		var o reflex.RecoveryOutcome
		if json.Unmarshal(ev.Data, &o) == nil {
			stats.Add(o)
		}
	}
	if len(stats.ByReasonAction) == 0 {
		return
	}
	fmt.Fprintf(w, "recovery outcomes:%s", "\n")
	for _, reason := range sortedKeys(stats.ByReasonAction) {
		for _, action := range sortedKeys(stats.ByReasonAction[reason]) {
			c := stats.ByReasonAction[reason][action]
			fmt.Fprintf(w, "  %s %s: %.0f%% success (%d/%d)%s", reason, action, c.Rate()*100, c.Success, c.Total, "\n")
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func printJudgeStats(w io.Writer, evs []event.Event) {
	counts := map[string]int{}
	for _, ev := range evs {
		if ev.Type != event.JudgeFailed {
			continue
		}
		var d struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.Kind != "" {
			counts[d.Kind]++
		}
	}
	if len(counts) == 0 {
		return
	}
	fmt.Fprintf(w, "judge failures:%s", "\n")
	for _, kind := range []string{"timeout", "provider", "unusable"} {
		if counts[kind] > 0 {
			fmt.Fprintf(w, "  %s: %d%s", kind, counts[kind], "\n")
		}
	}
}
