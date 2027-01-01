package run

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
	"github.com/Vala-Claims/temper/internal/arbiter"
	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/evaluator"
	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/provider"
	"github.com/Vala-Claims/temper/internal/reflex"
	"github.com/Vala-Claims/temper/internal/store"
	"github.com/Vala-Claims/temper/internal/workspace"
)

func (m *Manager) startExternal(ctx context.Context, opts Options, ws *workspace.Manager, dec arbiter.Decision, tried map[string]bool, id string) (store.Run, error) {
	m.rec.Provider = ""
	m.rec.Model = ""
	m.rec.Workspace = ws.Root()
	_ = m.Store.UpdateRun(ctx, m.rec)
	m.Hub.set(func(s *Snapshot) {
		s.Provider = ""
		s.Model = ""
		s.Workspace = ws.Root()
		s.Attach = "session+logs"
		s.JudgeOn = m.Cfg.Reflex.Judge.EffectiveEnabled()
		s.RoutingReasons = dec.Reasons
	})

	side, attach, err := m.openSidecar(opts, dec)
	if err != nil {
		return m.fail(ctx, err)
	}
	m.Hub.set(func(s *Snapshot) { s.Attach = attach })

	reqWS := ws.Root()
	if opts.CursorWorkspace != "" {
		reqWS = opts.CursorWorkspace
	}
	if side.SessionID() != "" {
		if !opts.Continuing {
			if p := strings.TrimSpace(opts.Goal); p != "" {
				if err := side.Inject(ctx, p); err != nil && !agent.IsInjectUnavailable(err) {
					return m.fail(ctx, err)
				}
			}
		}
	} else if _, err := side.Start(ctx, agent.TaskRequest{
		RunID: id, Prompt: opts.Goal, Workspace: reqWS, Session: opts.CursorSession,
	}); err != nil {
		soft := (side.ID() == "hermes" || side.ID() == "opencode" || side.ID() == "muse" || side.ID() == "goose" || side.ID() == "claude-code" || side.ID() == "codex") && !strings.Contains(err.Error(), "PATH")
		if soft {
			m.debug("sidecar.start", "err", err.Error(), "cmd", side.LaunchLine(), "id", side.ID())
		} else {
			return m.fail(ctx, err)
		}
	}

	if err := m.transition(ctx, StatePlanned); err != nil {
		return m.rec, err
	}
	emit := func(typ, actor string, data any) { m.emit(ctx, typ, actor, data) }

	eng := reflex.NewEngine(
		m.Cfg.Reflex.Detectors.ActionCycle.Repetitions,
		m.Cfg.Reflex.Detectors.RepeatedError.Threshold,
		m.Cfg.Reflex.Detectors.TokenBurn.Threshold,
		m.Cfg.Reflex.Detectors.Stagnation.Actions,
		m.Cfg.Reflex.Detectors.Regression.Enabled,
	)
	eng.ApplyTuning(reflexTuning(m.Cfg))
	ladder := reflex.NewLadder(sidecarRecovery(m.Cfg))
	if caps, err := side.Capabilities(ctx); err == nil && caps.ModelOverride {
		ladder = reflex.NewLadder(sidecarRecoveryCaps(m.Cfg, true))
	}
	ladder.ApplyConfig(ladderConfig(m.Cfg))
	for action, n := range opts.LadderAttempts {
		if n > 0 {
			ladder.Attempts[action] = n
		}
	}
	eval := &evaluator.Engine{
		Workdir: ws.Root(),
		Test:    m.Cfg.Evaluator.Test,
		Compile: m.Cfg.Evaluator.Compile,
		Timeout: m.Cfg.Shell.Timeout,
	}

	// Install the session before emitting AgentStarted: waiters on that
	// event call EnqueuePrompt, which requires m.sess to be non-nil.
	m.sess = &session{
		sidecar: side,
		ws:      ws,
		opts:    opts,
		tried:   tried,
		eng:     eng,
		ladder:  ladder,
		eval:    eval,
		approve: make(chan struct{}, 1),
		mode:    m.Cfg.Reflex.EffectiveMode(),
		ledger:  &arbiter.Ledger{},
		// The journaled queue carries over so a restart finishes what the
		// operator typed.
		prompts: opts.PendingPrompts,
	}

	emit(event.PlanCreated, side.ID(), map[string]any{"plan": "sidecar control plane"})
	emit(event.AgentStarted, side.ID(), map[string]any{
		"id": side.ID(), "command": side.LaunchLine(), "spawn": !opts.SkipSpawn, "attach": attach,
	})
	if sid := side.SessionID(); sid != "" {
		emit(event.SidecarBound, side.ID(), map[string]any{
			"agent": side.ID(), "session": sid, "workspace": reqWS, "attach": attach,
		})
	}
	if opts.SkipSpawn {
		m.debug("sidecar.plain", "cmd", side.LaunchLine(), "id", side.ID())
	}
	m.publishSessions(side, attach)
	m.debug("routing", "agent", m.rec.Agent, "sidecar", true, "spawn", !opts.SkipSpawn, "attach", attach, "continue", opts.Continuing)
	return m.driveExternal(ctx)
}

func (m *Manager) openSidecar(opts Options, dec arbiter.Decision) (agent.Sidecar, string, error) {
	if opts.Sidecar != nil {
		return opts.Sidecar, attachMode(opts.Sidecar.ID()), nil
	}
	if opts.Hermes != nil {
		if opts.SkipSpawn {
			opts.Hermes.Spawn = false
		}
		return opts.Hermes, "session+logs", nil
	}
	targets, err := resolveAttachTargets(opts, dec.Selected.Agent, m.Cfg)
	if err != nil {
		return nil, "", err
	}
	if len(targets) > 0 {
		return m.openAttached(opts, targets)
	}
	if spec, ok := agent.ExecSpec(dec.Selected.Agent, m.Cfg); ok {
		return agent.NewExec(dec.Selected.Agent, spec, !opts.SkipSpawn), "session+logs", nil
	}
	typ := agent.TypeOf(dec.Selected.Agent)
	switch typ {
	case "hermes":
		return agent.NewHermes(agentCommand(m.Cfg, dec.Selected.Agent, "hermes"), !opts.SkipSpawn), "session+logs", nil
	case "opencode":
		return agent.NewOpenCode(agentCommand(m.Cfg, dec.Selected.Agent, "opencode"), !opts.SkipSpawn), "session+logs", nil
	case "muse":
		return agent.NewMuse(agentCommand(m.Cfg, dec.Selected.Agent, "muse"), !opts.SkipSpawn), "session+logs", nil
	case "goose":
		return agent.NewGoose(agentCommand(m.Cfg, dec.Selected.Agent, "goose"), !opts.SkipSpawn), "session+logs", nil
	case "claude-code":
		return agent.NewClaudeCode(agentCommand(m.Cfg, dec.Selected.Agent, "claude"), !opts.SkipSpawn), "session+logs", nil
	case "codex":
		return agent.NewCodex(agentCommand(m.Cfg, dec.Selected.Agent, "codex"), !opts.SkipSpawn), "session+logs", nil
	case "cursor":
		return m.openCursor(opts)
	default:
		return nil, "", agent.UnimplementedError(dec.Selected.Agent)
	}
}

func agentCommand(cfg config.Config, selected, fallback string) string {
	cmd := fallback
	if a, ok := cfg.Agents[selected]; ok && a.Command != "" {
		return a.Command
	}
	if a, ok := cfg.Agents[fallback]; ok && a.Command != "" {
		return a.Command
	}
	return cmd
}

func (m *Manager) openAttached(opts Options, targets []agent.SessionPick) (agent.Sidecar, string, error) {
	var items []agent.Sidecar
	modes := map[string]bool{}
	for _, t := range targets {
		side, mode, err := m.startAttached(opts, t)
		if err != nil {
			return nil, "", err
		}
		items = append(items, side)
		modes[mode] = true
	}
	attach := "session+logs"
	if len(modes) == 1 && modes["ide-transcripts"] {
		attach = "ide-transcripts"
	} else if len(modes) > 1 {
		attach = "multi"
	}
	if len(items) == 1 {
		return items[0], attach, nil
	}
	name := "attach"
	if len(targets) > 0 {
		agents := map[string]bool{}
		for _, t := range targets {
			agents[agent.TypeOf(t.Agent)] = true
		}
		if len(agents) == 1 {
			for a := range agents {
				name = a
			}
		}
	}
	return agent.NewMux(name, items), attach, nil
}

func (m *Manager) startAttached(opts Options, t agent.SessionPick) (agent.Sidecar, string, error) {
	typ := agent.TypeOf(t.Agent)
	if typ == "" {
		typ = agent.Normalize(t.Agent)
	}
	ws := t.Workspace
	if ws == "" {
		ws = opts.Root
	}
	req := agent.TaskRequest{Workspace: ws, Session: t.SessionID, Prompt: opts.Goal}
	switch typ {
	case "cursor":
		c := agent.NewCursor()
		if _, err := c.Start(context.Background(), req); err != nil {
			return nil, "", err
		}
		return c, "ide-transcripts", nil
	case "hermes":
		h := agent.NewHermes(agentCommand(m.Cfg, t.Agent, "hermes"), false)
		if _, err := h.Start(context.Background(), req); err != nil {
			return nil, "", err
		}
		return h, "session+logs", nil
	case "opencode":
		o := agent.NewOpenCode(agentCommand(m.Cfg, t.Agent, "opencode"), false)
		if _, err := o.Start(context.Background(), req); err != nil {
			return nil, "", err
		}
		return o, "session+logs", nil
	case "muse":
		mu := agent.NewMuse(agentCommand(m.Cfg, t.Agent, "muse"), false)
		if _, err := mu.Start(context.Background(), req); err != nil {
			return nil, "", err
		}
		return mu, "session+logs", nil
	case "goose":
		g := agent.NewGoose(agentCommand(m.Cfg, t.Agent, "goose"), false)
		if _, err := g.Start(context.Background(), req); err != nil {
			return nil, "", err
		}
		return g, "session+logs", nil
	case "claude-code":
		cc := agent.NewClaudeCode(agentCommand(m.Cfg, t.Agent, "claude"), false)
		if _, err := cc.Start(context.Background(), req); err != nil {
			return nil, "", err
		}
		return cc, "session+logs", nil
	case "codex":
		cx := agent.NewCodex(agentCommand(m.Cfg, t.Agent, "codex"), false)
		if _, err := cx.Start(context.Background(), req); err != nil {
			return nil, "", err
		}
		return cx, "session+logs", nil
	default:
		if spec, ok := agent.ExecSpec(t.Agent, m.Cfg); ok {
			x := agent.NewExec(t.Agent, spec, false)
			if _, err := x.Start(context.Background(), req); err != nil {
				return nil, "", err
			}
			return x, "session+logs", nil
		}
		return nil, "", agent.UnimplementedError(t.Agent)
	}
}

func (m *Manager) openCursor(opts Options) (agent.Sidecar, string, error) {
	targets, err := resolveCursorTargets(opts, m.Cfg)
	if err != nil {
		return nil, "", err
	}
	if len(targets) == 0 {
		return agent.NewCursor(), "ide-transcripts", nil
	}
	picks := make([]agent.SessionPick, 0, len(targets))
	for _, t := range targets {
		picks = append(picks, agent.CursorToSessionPick(t))
	}
	return m.openAttached(opts, picks)
}

func resolveAttachTargets(opts Options, selectedAgent string, cfg config.Config) ([]agent.SessionPick, error) {
	if len(opts.AttachTargets) > 0 {
		return opts.AttachTargets, nil
	}
	// Legacy cursor-only fields.
	cps, err := resolveCursorTargets(opts, cfg)
	if err != nil {
		return nil, err
	}
	if len(cps) == 0 {
		// --session for hermes/opencode without AttachTargets
		sess := strings.TrimSpace(opts.CursorSession)
		if sess == "" || sess == "*" || strings.EqualFold(sess, "all") {
			return nil, nil
		}
		typ := agent.TypeOf(selectedAgent)
		if typ == "hermes" || typ == "opencode" || typ == "muse" || typ == "goose" || typ == "claude-code" || typ == "codex" {
			return []agent.SessionPick{{
				Agent: typ, SessionID: sess, Workspace: opts.CursorWorkspace,
			}}, nil
		}
		return nil, nil
	}
	out := make([]agent.SessionPick, 0, len(cps))
	for _, p := range cps {
		out = append(out, agent.CursorToSessionPick(p))
	}
	return out, nil
}

func resolveCursorTargets(opts Options, cfg config.Config) ([]agent.CursorPick, error) {
	if len(opts.CursorTargets) > 0 {
		return opts.CursorTargets, nil
	}
	sess := strings.TrimSpace(opts.CursorSession)
	all := opts.CursorAttachAll || sess == "*" || strings.EqualFold(sess, "all")
	if all {
		typ := agent.TypeOf(opts.Agent)
		if typ != "" && typ != "cursor" {
			return nil, nil
		}
		if agent.IsExec(opts.Agent, cfg) {
			return nil, nil
		}
		return agent.LiveCursorPicks()
	}
	if sess != "" {
		typ := agent.TypeOf(opts.Agent)
		if typ == "hermes" || typ == "opencode" || typ == "muse" || typ == "goose" || typ == "claude-code" || typ == "codex" {
			return nil, nil
		}
		if agent.IsExec(opts.Agent, cfg) {
			return nil, nil
		}
		if opts.CursorWorkspace != "" {
			return []agent.CursorPick{{SessionID: sess, Workspace: opts.CursorWorkspace}}, nil
		}
		p, err := agent.ResolveCursorPick(sess)
		if err != nil {
			return nil, err
		}
		return []agent.CursorPick{p}, nil
	}
	return nil, nil
}

func attachMode(id string) string {
	if id == "cursor" {
		return "ide-transcripts"
	}
	if id == "attach" || id == "mux" {
		return "multi"
	}
	return "session+logs"
}

func (m *Manager) driveExternal(ctx context.Context) (store.Run, error) {
	s := m.sess
	h := s.sidecar
	eng := s.eng
	eval := s.eval
	emit := func(typ, actor string, data any) { m.emit(ctx, typ, actor, data) }
	bound := false
	var lastState reflex.ProgressState
	var lastReasons string
	lastActivity := time.Now()
	budgetUnenforced := false
	tick := time.NewTicker(time.Second)
	defer tick.Stop()

	for {
		if err := ctx.Err(); err != nil {
			_ = h.Interrupt(ctx, h.SessionID())
			return m.cancel(ctx)
		}
		if s.pending == nil {
			if err := m.ensureState(ctx, StateExecuting); err != nil {
				return m.rec, err
			}
		}

		ings, pollErr := h.Poll(ctx)
		if pollErr != nil {
			m.debug("sidecar.poll", "err", pollErr.Error(), "id", h.ID())
		}
		userOnly := sidecarUserOnly(ings)
		goalShift := false
		approvalPending := false
		for i, ing := range ings {
			if ing.Type == event.UserMessage {
				text := strings.TrimSpace(fmt.Sprint(ing.Data["text"]))
				origKind, _ := ing.Data["kind"].(string)
				if systemNoise(text) {
					ing.Data["kind"] = "ack"
					ing.Data["same_goal"] = true
					ings[i] = ing
					emit(ing.Type, h.ID(), ing.Data)
					continue
				}
				if ing.Data == nil {
					ing.Data = map[string]any{}
				}
				if origKind == "approval" {
					ing.Data["kind"] = "approval"
					ing.Data["same_goal"] = true
					approvalPending = true
					ings[i] = ing
					emit(ing.Type, h.ID(), ing.Data)
					continue
				}
				kind := classifyTurn(s.opts.Goal, text)
				ing.Data["kind"] = kind
				ing.Data["same_goal"] = kind != turnNew
				ings[i] = ing
				if m.adoptUserGoal(ctx, text, kind) {
					goalShift = true
				}
				if kind == turnNew {
					eng.Reset()
					s.stagnation = 0
					s.thinkChars = 0
					s.step = 0
					s.phaseCompl = 0
					s.phasePrompt = 0
				}
			}
			emit(ing.Type, h.ID(), ing.Data)
		}
		if approvalPending {
			lastActivity = time.Now()
			m.Hub.set(func(snap *Snapshot) {
				snap.PendingRecovery = "approval"
				snap.PendingReasons = []string{"approval"}
			})
			_ = m.transition(ctx, StateWaitingHuman)
			select {
			case <-ctx.Done():
				_ = h.Interrupt(ctx, h.SessionID())
				return m.cancel(ctx)
			case <-s.approve:
				if err := m.applyPending(ctx, emit); err != nil {
					return m.rec, err
				}
			case <-tick.C:
			}
			continue
		}
		if goalShift {
			lastState = ""
			lastReasons = ""
		}
		actionNorms, errFPs, meaningful, thinkDelta, _, thinkText := sidecarSignals(ings)
		s.thinkChars += thinkDelta
		thinkOnly := s.thinkChars > 0 && len(actionNorms) == 0 && !meaningful
		if id := h.SessionID(); id != "" {
			m.publishSessions(h, attachMode(h.ID()))
			if !bound {
				bound = true
				emit(event.AgentStarted, h.ID(), map[string]any{"id": h.ID(), "session": id})
				emit(event.SidecarBound, h.ID(), map[string]any{
					"agent": h.ID(), "session": id, "workspace": m.rec.Workspace, "attach": attachMode(h.ID()),
				})
			}
		}

		m.drainPromptQueue(ctx, emit, ings)

		// Wait for Hermes to come up — do not assess or spam starting events.
		if !bound && len(ings) == 0 {
			select {
			case <-ctx.Done():
				_ = h.Interrupt(ctx, h.SessionID())
				return m.cancel(ctx)
			case <-s.approve:
				if err := m.applyPending(ctx, emit); err != nil {
					return m.rec, err
				}
			case <-tick.C:
			}
			continue
		}

		// Empty 1s polls are not a turn. Thinking growth still arrives as ingest
		// when Hermes flushes or updates the last assistant row.
		if len(ings) == 0 {
			m.drainPromptQueue(ctx, emit, ings)
			if m.shouldApplyPending() {
				if err := m.applyPending(ctx, emit); err != nil {
					return m.rec, err
				}
			}
			if m.rec.State == StateWaitingHuman || m.Hub.Get().PendingRecovery == "approval" {
				lastActivity = time.Now()
			}
			if bound && m.silenceTimeout() > 0 && time.Since(lastActivity) > m.silenceTimeout() {
				emit(event.StagnationDetected, "reflex", reflex.Assessment{
					State: reflex.Stalled, Score: 0.1, Reasons: []string{"silence"},
				})
				s.step++
				m.Hub.set(func(snap *Snapshot) { snap.Step = s.step })
				if err := m.externalRecover(ctx, h, emit); err != nil {
					return m.rec, err
				}
				lastActivity = time.Now()
				continue
			}
			select {
			case <-ctx.Done():
				_ = h.Interrupt(ctx, h.SessionID())
				return m.cancel(ctx)
			case <-s.approve:
				if err := m.applyPending(ctx, emit); err != nil {
					return m.rec, err
				}
			case <-tick.C:
			}
			continue
		}
		lastActivity = time.Now()

		if userOnly {
			if m.shouldApplyPending() {
				if err := m.applyPending(ctx, emit); err != nil {
					return m.rec, err
				}
			}
			select {
			case <-ctx.Done():
				_ = h.Interrupt(ctx, h.SessionID())
				return m.cancel(ctx)
			case <-s.approve:
				if err := m.applyPending(ctx, emit); err != nil {
					return m.rec, err
				}
			case <-tick.C:
			}
			continue
		}

		s.step++
		m.Hub.set(func(snap *Snapshot) { snap.Step = s.step })

		repoHash := ""
		if s.ws != nil {
			if status, serr := s.ws.Status(); serr == nil && strings.TrimSpace(status) != "" {
				content, _ := s.ws.Diff()
				repoHash = reflex.Fingerprint(status + "\n" + content)
			}
		}
		if meaningful || sidecarExploratory(actionNorms) {
			s.stagnation = 0
		} else {
			s.stagnation++
		}
		var evalPassed *bool
		var prevEvalPass *bool
		if eval.Test != "" || eval.Compile != "" {
			if evals := eval.RunAll(ctx); len(evals) > 0 {
				passed := evaluator.AllPassed(evals)
				evalPassed = &passed
				prevEvalPass = s.prevPass
				if passed {
					s.prevPass = &passed
				}
			}
		}
		if len(actionNorms) > 0 || meaningful {
			s.thinkChars = 0
		}
		if thinkText != "" {
			eng.ObserveThink(thinkText)
		}
		assess := eng.Assess(reflex.Signals{
			Actions:      actionNorms,
			Errors:       errFPs,
			Tokens:       s.phaseCompl,
			TokenBurn:    m.Cfg.Reflex.Detectors.TokenBurn.Threshold,
			StagnationN:  s.stagnation,
			Step:         s.step,
			Meaningful:   meaningful,
			ThinkChars:   s.thinkChars,
			ThinkOnly:    thinkOnly,
			ThinkText:    thinkText,
			RepoHash:     repoHash,
			EvalPassed:   evalPassed,
			PrevEvalPass: prevEvalPass,
		})
		for _, n := range actionNorms {
			eng.ObserveAction(n)
		}
		for _, fp := range errFPs {
			eng.ObserveError(fp)
		}
		assess, judgeUsed, _ := m.applyJudge(ctx, assess, s.phaseCompl, "")
		reasonKey := strings.Join(assess.Reasons, ",")
		if assess.State != lastState || reasonKey != lastReasons {
			emit(event.ProgressEvaluated, "reflex", map[string]any{
				"state": assess.State, "score": assess.Score, "reasons": assess.Reasons, "judge": judgeUsed,
			})
			lastState = assess.State
			lastReasons = reasonKey
		}
		m.Hub.set(func(snap *Snapshot) {
			snap.Reflex = assess
			snap.Progress = assess.Score
			snap.LastEvalSeq = m.seqNow()
			snap.ReflexMode = m.mode()
			snap.JudgeOn = m.Cfg.Reflex.Judge.EffectiveEnabled()
		})

		m.scorePendingOutcome(ctx, assess.State, false)
		switch assess.State {
		case reflex.Progressing:
			s.ladder.NoteProgress()
		case reflex.Complete:
			return m.complete(ctx, true)
		}
		// No usage data arrives from a sidecar, so a cost budget cannot
		// be enforced here. Say so once per run, then continue: a
		// tokenless sidecar turn is not itself a budget breach.
		if m.Cfg.Temper.Budget.MaxCostPerTask > 0 && s.phasePrompt+s.phaseCompl == 0 && !budgetUnenforced {
			budgetUnenforced = true
			emit(event.BudgetUnenforced, "runtime", map[string]any{"limit": m.Cfg.Temper.Budget.MaxCostPerTask})
		}
		if s.opts.MaxSteps > 0 && s.step >= s.opts.MaxSteps {
			return m.fail(ctx, fmt.Errorf("step limit %d reached", s.opts.MaxSteps))
		}
		switch assess.State {
		case reflex.Looping, reflex.Regressing, reflex.Stalled:
			if assess.State == reflex.Looping {
				emit(event.LoopDetected, "reflex", assess)
				m.Hub.set(func(snap *Snapshot) { snap.LastLoopSeq = m.seqNow() })
			}
			if assess.State == reflex.Stalled {
				emit(event.StagnationDetected, "reflex", assess)
			}
			if assess.State == reflex.Regressing {
				emit(event.RegressionDetected, "reflex", assess)
			}
			// Off mode observes but never intervenes.
			if m.mode() == config.ReflexOff {
				break
			}
			if s.pending == nil {
				if d := s.ladder.Cooldown(); d > 0 {
					emit(event.RecoveryDeferred, "reflex", map[string]any{
						"cooldown_ms": d.Milliseconds(), "state": string(assess.State),
					})
					break
				}
				action, ok, why := s.ladder.NextFor(assess, m.recoveryStats(ctx))
				if !ok {
					return m.fail(ctx, fmt.Errorf("recovery exhausted"))
				}
				if err := m.offerRecovery(ctx, action, assess, why, emit); err != nil {
					return m.rec, err
				}
			}
		}

		if m.shouldApplyPending() {
			if err := m.applyPending(ctx, emit); err != nil {
				return m.rec, err
			}
		}

		select {
		case <-ctx.Done():
			_ = h.Interrupt(ctx, h.SessionID())
			return m.cancel(ctx)
		case <-s.approve:
			if err := m.applyPending(ctx, emit); err != nil {
				return m.rec, err
			}
		case <-tick.C:
		}
	}
}

func (m *Manager) silenceTimeout() time.Duration {
	if m.Cfg.Reflex.SilenceTimeout > 0 {
		return m.Cfg.Reflex.SilenceTimeout
	}
	return 0
}

// externalRecover enters recovery after silence: the ladder picks the
// action and offerRecovery applies it.
func (m *Manager) externalRecover(ctx context.Context, h agent.Sidecar, emit func(string, string, any)) error {
	s := m.sess
	if s.pending != nil || m.mode() == config.ReflexOff {
		return nil
	}
	if d := s.ladder.Cooldown(); d > 0 {
		emit(event.RecoveryDeferred, "reflex", map[string]any{"cooldown_ms": d.Milliseconds(), "state": string(reflex.Stalled)})
		return nil
	}
	assess := reflex.Assessment{State: reflex.Stalled, Score: 0.1, Reasons: []string{"silence"}}
	action, ok, why := s.ladder.NextFor(assess, m.recoveryStats(ctx))
	if !ok {
		if _, err := m.fail(ctx, fmt.Errorf("recovery exhausted")); err != nil {
			return err
		}
		return nil
	}
	return m.offerRecovery(ctx, action, assess, why, emit)
}

func sidecarExploratory(actions []string) bool {
	for _, a := range actions {
		if reflex.IsExploratory(a, "") {
			return true
		}
	}
	return false
}

func sidecarUserOnly(ings []agent.Ingest) bool {
	hasUser := false
	for _, ing := range ings {
		switch ing.Type {
		case event.UserMessage:
			hasUser = true
		case event.ToolRequested, event.ToolCompleted, event.ModelThinking, event.ModelCompleted:
			return false
		}
	}
	return hasUser
}

func sidecarSignals(ings []agent.Ingest) (actions, errors []string, meaningful bool, thinkChars int, thinkOnly bool, thinkText string) {
	hasTool := false
	hasText := false
	for _, ing := range ings {
		switch ing.Type {
		case event.ToolRequested:
			hasTool = true
			actions = append(actions, reflex.NormalizeAction(fmt.Sprint(ing.Data["tool"]), fmt.Sprint(ing.Data["args"])))
		case event.ToolCompleted:
			if e, _ := ing.Data["error"].(string); e != "" {
				errors = append(errors, reflex.FingerprintError(e))
			}
			if !sidecarNoop(ing) {
				meaningful = true
			}
		case event.ModelThinking:
			thinkChars += ingestInt(ing.Data, "delta")
			if p := strings.TrimSpace(fmt.Sprint(ing.Data["preview"])); p != "" && p != "<nil>" {
				if thinkText != "" {
					thinkText += "\n"
				}
				thinkText += p
			}
		case event.ModelCompleted:
			hasText = true
			meaningful = true
		}
	}
	thinkOnly = thinkChars > 0 && !hasTool && !hasText && !meaningful
	return actions, errors, meaningful, thinkChars, thinkOnly, thinkText
}

func ingestInt(data map[string]any, key string) int {
	switch v := data[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

func sidecarNoop(ing agent.Ingest) bool {
	if e, _ := ing.Data["error"].(string); e != "" {
		return true
	}
	tool := strings.ToLower(fmt.Sprint(ing.Data["tool"]))
	out := strings.ToLower(fmt.Sprint(ing.Data["output"]))
	if strings.Contains(out, "file unchanged") || strings.Contains(out, `"status": "unchanged"`) {
		return true
	}
	if strings.Contains(out, "blocked:") {
		return true
	}
	switch tool {
	case "tool_search", "tool_describe", "skills_list", "skill_view":
		return true
	}
	if discoveryMiss(out) {
		return true
	}
	return false
}

func discoveryMiss(out string) bool {
	if out == "" {
		return false
	}
	for _, p := range []string{
		"not available in this session",
		"not a deferrable tool",
		`"not_found"`,
		`"matches": []`,
		`"matches":[]`,
		"no cached tokens",
		"non-interactive environment",
		"failed to connect",
		"oauth error",
		"requires an interactive terminal",
	} {
		if strings.Contains(out, p) {
			return true
		}
	}
	return false
}

func systemNoise(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	return strings.HasPrefix(t, "[system:") || strings.HasPrefix(t, "[important:")
}

func (m *Manager) mode() string {
	m.modeMu.Lock()
	defer m.modeMu.Unlock()
	if m.sess != nil && m.sess.mode != "" {
		return config.NormalizeReflexMode(m.sess.mode)
	}
	return m.Cfg.Reflex.EffectiveMode()
}

func (m *Manager) SetReflexMode(mode string) string {
	mode = config.NormalizeReflexMode(mode)
	m.Cfg.Reflex.Mode = mode
	if m.sess != nil {
		m.modeMu.Lock()
		m.sess.mode = mode
		m.modeMu.Unlock()
		if mode == config.ReflexAuto && m.sess.pending != nil && m.sess.pending.Action != "human" {
			select {
			case m.sess.approve <- struct{}{}:
			default:
			}
		}
	}
	m.Hub.set(func(s *Snapshot) { s.ReflexMode = mode })
	if path := config.ProjectConfigFile(m.ConfigFiles); path != "" {
		_ = config.PersistReflexMode(path, mode)
	}
	return mode
}

func (m *Manager) ToggleReflexMode() string {
	next := config.ReflexAuto
	if m.mode() == config.ReflexAuto {
		next = config.ReflexHuman
	}
	return m.SetReflexMode(next)
}

func (m *Manager) ApproveRecovery() {
	if m.sess == nil {
		return
	}
	select {
	case m.sess.approve <- struct{}{}:
	default:
	}
}

// recoverySummary builds the bounded failed-attempt summary attached to a
// recovery injection. It reads the engine's normalized tails, the ladder's
// attempt ledger, and the evaluator's consecutive-failure run — all derived
// from the same journaled events that drive the detectors. The summary goes
// in the RecoveryStarted event so the audit trail carries what the agent was
// told not to repeat. Empty summaries render "" so fresh runs keep the
// current prompt shape.
func recoverySummary(s *session, cfg config.Config) string {
	if s == nil || s.eng == nil || s.ladder == nil {
		return ""
	}
	if !cfg.Reflex.RecoverySummary {
		return ""
	}
	actions, errors := s.eng.Histories()
	actions = reflex.Last(actions, reflex.SummaryWindow)
	errors = reflex.Last(errors, reflex.SummaryWindow)
	_, failRun := s.eng.EvalVerdict()
	return reflex.SummarizeAttempts(actions, errors, s.ladder.AttemptLedger(), s.ladder.Order(), failRun).Render()
}

func (m *Manager) offerRecovery(ctx context.Context, action string, assess reflex.Assessment, why string, emit func(string, string, any)) error {
	if err := m.transition(ctx, StateRecovering); err != nil {
		return err
	}
	pending := m.mode() == config.ReflexHuman || action == "human"
	summary := recoverySummary(m.sess, m.Cfg)
	payload := map[string]any{"action": action, "pending": pending}
	if why != "" {
		payload["why"] = why
	}
	if summary != "" {
		payload["summary"] = summary
	}
	emit(event.RecoveryStarted, "reflex", payload)
	if len(assess.Reasons) > 0 {
		m.beginOutcome(action, assess.Reasons[0])
	}
	m.debug("recovery", "action", action, "pending", pending, "state", assess.State)
	m.sess.pending = &pendingRec{Action: action, Assess: assess, Summary: summary}
	m.Hub.set(func(s *Snapshot) {
		s.RecoveryRung = action
		s.PendingRecovery = action
		s.PendingReasons = append([]string(nil), assess.Reasons...)
		s.ReflexMode = m.mode()
	})
	if pending {
		_ = m.transition(ctx, StateWaitingHuman)
		return nil
	}
	return m.applyPending(ctx, emit)
}

func (m *Manager) shouldApplyPending() bool {
	if m.sess == nil || m.sess.pending == nil {
		return false
	}
	if m.sess.pending.Action == "human" || m.sess.pending.Held {
		return false
	}
	return m.mode() == config.ReflexAuto
}

func (m *Manager) waitApprove(ctx context.Context, tick func()) error {
	for {
		if m.sess == nil || m.sess.pending == nil {
			return nil
		}
		if m.shouldApplyPending() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-m.sess.approve:
			return nil
		case <-time.After(200 * time.Millisecond):
			if tick != nil {
				tick()
			}
		}
	}
}

func (m *Manager) applyPending(ctx context.Context, emit func(string, string, any)) error {
	if m.sess == nil || m.sess.pending == nil {
		return nil
	}
	p := m.sess.pending
	if err := m.transition(ctx, StateRecovering); err != nil {
		return err
	}
	prompt := recoveryPrompt(p.Action, m.sess.opts.Goal, p.Assess)
	if p.Summary != "" {
		prompt += p.Summary
	}
	switch p.Action {
	case "rollback":
		if m.sess.ws == nil || m.sess.lastCheckpoint == "" {
			emit(event.RecoveryFailed, "reflex", map[string]any{"action": p.Action, "error": "no checkpoint to roll back to"})
			p.Held = true
			_ = m.transition(ctx, StateWaitingHuman)
			return nil
		}
		if err := m.sess.ws.Rollback(m.sess.lastCheckpoint); err != nil {
			emit(event.RecoveryFailed, "reflex", map[string]any{"action": p.Action, "error": err.Error()})
			p.Held = true
			p.LastErr = err.Error()
			_ = m.transition(ctx, StateWaitingHuman)
			return nil
		}
		prompt += fmt.Sprintf(" Temper rolled the workspace back to checkpoint %s. Retry from that state with a different approach.", shortHash(m.sess.lastCheckpoint))
		emit(event.CheckpointRestored, "reflex", map[string]any{"action": p.Action, "hash": m.sess.lastCheckpoint})
	case "fork":
		if m.sess.ws == nil || m.sess.lastCheckpoint == "" {
			emit(event.RecoveryFailed, "reflex", map[string]any{"action": p.Action, "error": "no checkpoint to fork from"})
			p.Held = true
			_ = m.transition(ctx, StateWaitingHuman)
			return nil
		}
		branch, ferr := m.sess.ws.ForkAttempt(m.rec.ID, m.sess.forkAttempts+1, m.sess.lastCheckpoint)
		if ferr != nil {
			emit(event.RecoveryFailed, "reflex", map[string]any{"action": p.Action, "error": ferr.Error()})
			p.Held = true
			p.LastErr = ferr.Error()
			_ = m.transition(ctx, StateWaitingHuman)
			return nil
		}
		m.sess.forkAttempts++
		prompt += fmt.Sprintf(" Temper preserved this attempt on branch %s and reset to checkpoint %s. Try a fundamentally different approach.", branch, shortHash(m.sess.lastCheckpoint))
		emit(event.CheckpointRestored, "reflex", map[string]any{"action": p.Action, "hash": m.sess.lastCheckpoint, "branch": branch})
	case "switch_model":
		fromProv, fromModel := m.rec.Provider, m.rec.Model
		switched, toProv, toModel := m.escalateModel(ctx, emit)
		if switched {
			prompt += fmt.Sprintf(" Temper switched from %s/%s to %s/%s. Continue with the new model.",
				fromProv, fromModel, toProv, toModel)
			emit(event.StrategyChanged, "reflex", map[string]any{
				"action": p.Action, "from": fromProv + "/" + fromModel, "to": toProv + "/" + toModel,
				"provider": toProv, "model": toModel,
			})
		} else {
			prompt += " Switch to a different model and retry."
			emit(event.StrategyChanged, "reflex", map[string]any{
				"action": p.Action, "from": fromProv + "/" + fromModel, "escalated": false,
			})
		}
	case "switch_agent":
		to, ok := pickHandoffAgent(m.Cfg, m.rec.Agent)
		if !ok {
			emit(event.RecoveryFailed, "reflex", map[string]any{"action": p.Action, "error": "no handoff target"})
			p.Held = true
			_ = m.transition(ctx, StateWaitingHuman)
			return nil
		}
		if err := m.switchSidecar(ctx, to, emit); err != nil {
			emit(event.RecoveryFailed, "reflex", map[string]any{"action": p.Action, "error": err.Error(), "to": to})
			p.Held = true
			p.LastErr = err.Error()
			_ = m.transition(ctx, StateWaitingHuman)
			return nil
		}
		emit(event.StrategyChanged, "reflex", map[string]any{"action": p.Action, "to": to})
		emit(event.RecoveryCompleted, "reflex", map[string]any{"action": p.Action, "to": to})
		m.clearPending()
		return m.transition(ctx, StateExecuting)
	case "human":
		emit(event.StrategyChanged, "reflex", map[string]any{"action": p.Action})
		emit(event.RecoveryCompleted, "reflex", map[string]any{"action": p.Action})
		m.clearPending()
		return nil
	}
	if m.sess.sidecar != nil {
		if err := m.sess.sidecar.Inject(ctx, prompt); err != nil {
			p.Held = true
			p.LastErr = err.Error()
			kind := "inject"
			if agent.IsLiveOwner(err) {
				kind = "live_owner"
			}
			if agent.IsInjectUnavailable(err) {
				kind = "inject_unavailable"
			}
			emit(event.RecoveryFailed, m.sess.sidecar.ID(), map[string]any{
				"action": p.Action, "error": err.Error(), "kind": kind,
			})
			m.debug("recovery.failed", "action", p.Action, "kind", kind, "err", err.Error())
			m.Hub.set(func(s *Snapshot) {
				s.PendingRecovery = p.Action
				s.PendingReasons = append([]string{kind}, p.Assess.Reasons...)
			})
			_ = m.transition(ctx, StateWaitingHuman)
			return nil
		}
	} else if m.sess.native != nil {
		m.sess.native.Inject("user", prompt)
	}
	if p.Action != "switch_model" {
		emit(event.StrategyChanged, "reflex", map[string]any{"action": p.Action})
	}
	emit(event.RecoveryCompleted, "reflex", map[string]any{"action": p.Action})
	m.clearPending()
	return m.transition(ctx, StateExecuting)
}

// escalateModel changes the active native provider/model, or records a model
// override for sidecars that advertise ModelOverride. Returns whether a real
// change was applied and the new provider/model ids.
func (m *Manager) escalateModel(ctx context.Context, emit func(string, string, any)) (bool, string, string) {
	if m.sess == nil {
		return false, m.rec.Provider, m.rec.Model
	}
	curProv, curModel := m.rec.Provider, m.rec.Model
	if m.sess.tried == nil {
		m.sess.tried = map[string]bool{}
	}
	if curProv != "" {
		m.sess.tried[curProv] = true
	}

	// Prefer another model on the same provider when native.
	if m.sess.native != nil && curProv != "" {
		if names, err := provider.ModelNames(ctx, m.Cfg, curProv); err == nil {
			for _, name := range names {
				if name != "" && name != curModel {
					m.sess.native.SetModel(name)
					m.rec.Model = name
					m.sess.opts.Model = name
					m.Hub.set(func(s *Snapshot) {
						s.Model = name
						s.RoutingReasons = []string{"switch_model same-provider alternate"}
					})
					_ = m.Store.UpdateRun(ctx, m.rec)
					emit(event.RoutingDecided, "arbiter", map[string]any{
						"selected": map[string]string{"provider": curProv, "model": name},
						"reasons":  []string{"switch_model same-provider alternate"},
					})
					m.debug("switch_model", "provider", curProv, "from", curModel, "to", name)
					return true, curProv, name
				}
			}
		}
	}

	// Next usable provider (native).
	if m.sess.native != nil {
		if p, ok := m.fallbackProvider(ctx, m.sess.tried, emit); ok {
			m.sess.native.SetProvider(p, m.rec.Model)
			m.sess.opts.Model = m.rec.Model
			m.debug("switch_model", "provider", m.rec.Provider, "model", m.rec.Model, "via", "fallbackProvider")
			return true, m.rec.Provider, m.rec.Model
		}
	}

	// Sidecar with ModelOverride: pick a configured alternate and inject guidance.
	if m.sess.sidecar != nil {
		caps, _ := m.sess.sidecar.Capabilities(ctx)
		if caps.ModelOverride {
			alt := alternateSidecarModel(m.Cfg, m.sess.sidecar.ID(), curModel)
			if alt != "" && alt != curModel {
				m.rec.Model = alt
				m.sess.opts.Model = alt
				m.Hub.set(func(s *Snapshot) {
					s.Model = alt
					s.RoutingReasons = []string{"switch_model sidecar ModelOverride"}
				})
				_ = m.Store.UpdateRun(ctx, m.rec)
				emit(event.RoutingDecided, "arbiter", map[string]any{
					"selected": map[string]string{"agent": m.sess.sidecar.ID(), "model": alt},
					"reasons":  []string{"switch_model sidecar ModelOverride"},
				})
				m.debug("switch_model", "sidecar", m.sess.sidecar.ID(), "from", curModel, "to", alt)
				return true, m.rec.Provider, alt
			}
		}
	}
	return false, curProv, curModel
}

func alternateSidecarModel(cfg config.Config, agentID, current string) string {
	_ = agentID
	for _, cand := range []string{
		provider.DefaultModel(cfg, "anthropic"),
		provider.DefaultModel(cfg, "openai"),
		provider.DefaultModel(cfg, "ollama"),
		"gpt-6.3-astra", "claude-sonnet-4-6", "llama3.2",
	} {
		if cand != "" && cand != current {
			return cand
		}
	}
	return ""
}

func (m *Manager) clearPending() {
	if m.sess != nil {
		m.sess.pending = nil
	}
	m.Hub.set(func(s *Snapshot) {
		s.PendingRecovery = ""
		s.PendingReasons = nil
	})
}
