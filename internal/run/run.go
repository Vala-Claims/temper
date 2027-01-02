package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
	"github.com/Vala-Claims/temper/internal/arbiter"
	"github.com/Vala-Claims/temper/internal/artifact"
	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/evaluator"
	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/provider"
	"github.com/Vala-Claims/temper/internal/reflex"
	"github.com/Vala-Claims/temper/internal/store"
	"github.com/Vala-Claims/temper/internal/workspace"
)

const (
	StateCreated      = "created"
	StateClassified   = "classified"
	StatePlanned      = "planned"
	StateExecuting    = "executing"
	StateEvaluating   = "evaluating"
	StateRecovering   = "recovering"
	StateCompleted    = "completed"
	StateFailed       = "failed"
	StateCancelled    = "cancelled"
	StateWaitingHuman = "waiting_human"
)

type Snapshot struct {
	RunID            string
	Goal             string
	ActiveGoal       string
	State            string
	Agent            string
	Provider         string
	Model            string
	Workspace        string
	Events           []event.Event
	Progress         float64
	Step             int
	Started          time.Time
	Reflex           reflex.Assessment
	RecoveryRung     string
	JudgeOn          bool
	JudgeUsed        bool
	AwaitReply       bool
	TokensWorker     int
	TokensPrompt     int
	TokensCompletion int
	TokensJudge      int
	BudgetUsed       float64
	BudgetMax        float64
	// CostEstimate is true when any ledger entry used the flat estimate.
	CostEstimate bool
	LastEvalSeq  uint64
	LastLoopSeq  uint64
	Done         bool
	// Verified is true only when the finishing step passed a configured evaluator.
	Verified        bool
	Err             string
	ReflexMode      string
	PendingRecovery string
	PendingReasons  []string
	RoutingReasons  []string
	SessionID       string
	Attach          string
	Sessions        []BoundSession
	FocusSession    string
	// PendingPrompts counts queued-but-undelivered operator prompts.
	PendingPrompts int
	// Draft is the newest typed-but-unsent operator prompt.
	Draft string
}

type Hub struct {
	mu   sync.RWMutex
	snap Snapshot
}

func (h *Hub) Get() Snapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	s := h.snap
	s.Events = append([]event.Event(nil), h.snap.Events...)
	s.Sessions = append([]BoundSession(nil), h.snap.Sessions...)
	return s
}

func (h *Hub) set(fn func(*Snapshot)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fn(&h.snap)
}

type Options struct {
	Goal            string
	Root            string
	Branch          string
	BaseBranch      string
	Agent           string
	Provider        string
	Model           string
	Plain           bool
	Prov            provider.Provider
	PinnedNative    bool // use the supplied native provider without discovery or fallback
	MaxSteps        int
	SkipSpawn       bool
	Hermes          *agent.Hermes
	Sidecar         agent.Sidecar
	CursorWorkspace string
	CursorSession   string
	CursorAttachAll bool
	CursorTargets   []agent.CursorPick
	AttachTargets   []agent.SessionPick
	// Continuing resumes an existing Temper run (no CreateRun).
	Continuing bool
	// LadderAttempts restores recovery ladder progress on continue.
	LadderAttempts map[string]int
	// PendingPrompts restores the queued-but-undelivered prompt queue on
	// continue, rebuilt from the journaled prompt events.
	PendingPrompts []string
}

type pendingRec struct {
	Action  string
	Assess  reflex.Assessment
	Held    bool
	LastErr string
	// Summary is the bounded failed-attempt paragraph appended to the
	// recovery prompt, also carried on the RecoveryStarted event.
	Summary string
}

type session struct {
	native      *agent.Native
	sidecar     agent.Sidecar
	ws          *workspace.Manager
	opts        Options
	tried       map[string]bool
	eng         *reflex.Engine
	ladder      *reflex.Ladder
	eval        *evaluator.Engine
	prevPass    *bool
	stagnation  int
	step        int
	workerTok   int
	judgeTok    int
	promptTok   int
	complTok    int
	phasePrompt int
	phaseCompl  int
	pending     *pendingRec
	// pendingOutcome is the recovery awaiting its OutcomeWindow verdict.
	pendingOutcome *pendingOutcome
	approve        chan struct{}
	mode           string
	thinkChars     int
	// lastCheckpoint is the newest workspace checkpoint hash, the target
	// for rollback/fork recovery. Empty when nothing is checkpointed yet.
	lastCheckpoint string
	// ledger accumulates per-provider cost/latency accounting.
	ledger *arbiter.Ledger
	// forkAttempts counts fork recoveries this run, naming attempt branches.
	forkAttempts int
	prompts      []string // user prompts queued while sidecar is busy
	toolOpen     int      // outstanding tool.requested without completed
}

type Manager struct {
	Cfg         config.Config
	Store       *store.Store
	Arts        *artifact.Store
	Hub         *Hub
	Log         *slog.Logger
	ConfigFiles []string
	seq         uint64
	seqMu       sync.Mutex
	promptMu    sync.Mutex
	modeMu      sync.Mutex
	rec         store.Run
	sess        *session
	// handoffSidecar, when set (tests), supplies the next sidecar for switch_agent.
	handoffSidecar func(id string) agent.Sidecar
}

func Open(cfg config.Config, root string) (*Manager, error) {
	data := config.DataDir(root)
	if err := os.MkdirAll(filepath.Join(data, "artifacts"), 0o755); err != nil {
		return nil, err
	}
	st, err := store.Open(filepath.Join(data, "temper.db"))
	if err != nil {
		return nil, err
	}
	arts, err := artifact.Open(filepath.Join(data, "artifacts"))
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	return &Manager{
		Cfg:   cfg,
		Store: st,
		Arts:  arts,
		Hub:   &Hub{},
		Log:   slog.Default(),
	}, nil
}

func (m *Manager) Close() error {
	if m.Store != nil {
		return m.Store.Close()
	}
	return nil
}

func (m *Manager) Execute(ctx context.Context, opts Options) (store.Run, error) {
	if opts.MaxSteps <= 0 {
		opts.MaxSteps = 24
	}
	m.seq = 0
	id := newID()
	ws, err := workspace.New(opts.Root, config.DataDir(opts.Root))
	if err != nil {
		return store.Run{}, err
	}
	var discovered provider.Status
	var dec arbiter.Decision
	if opts.PinnedNative {
		if opts.Agent != "native" || opts.Prov == nil || opts.Provider == "" || opts.Provider != opts.Prov.ID() || opts.Model == "" || len(opts.AttachTargets) > 0 {
			return store.Run{}, fmt.Errorf("pinned native run requires an exact provider and model, with no attachments")
		}
		if ok, why := arbiter.RouteAllowed(m.Cfg, opts.Agent, opts.Provider); !ok {
			return store.Run{}, fmt.Errorf("pinned route prohibited: %s", why)
		}
		if m.Cfg.Reflex.EffectiveMode() != config.ReflexOff || m.Cfg.Reflex.Judge.EffectiveEnabled() {
			return store.Run{}, fmt.Errorf("pinned native run requires recovery and the judge to be disabled")
		}
		dec = arbiter.Decision{Selected: arbiter.Candidate{Agent: opts.Agent, Provider: opts.Provider, Model: opts.Model, Score: 1}, Reasons: []string{"pinned to the reserved worker"}}
	} else {
		discovered = provider.Discover(ctx, m.Cfg)
		dec = arbiter.SelectWithStatus(m.Cfg, opts.Agent, opts.Provider, opts.Model, discovered)
		dec.Languages = arbiter.DetectLanguages(opts.Root)
	}
	if len(opts.AttachTargets) > 0 {
		if dec.Selected.Agent == "" || dec.Selected.Agent == "native" {
			dec.Selected.Agent = opts.AttachTargets[0].Agent
		}
	}
	external := agent.IsExternalCfg(dec.Selected.Agent, m.Cfg) || len(opts.AttachTargets) > 0
	if external {
		if len(opts.AttachTargets) == 0 && !agent.ImplementedCfg(dec.Selected.Agent, m.Cfg) {
			return store.Run{}, agent.UnimplementedError(dec.Selected.Agent)
		}
		ws.Attach()
	} else if err := m.prepareWorkspace(ws, id, opts); err != nil {
		return store.Run{}, err
	}
	if opts.PinnedNative && ws.Root() == ws.RepoRoot {
		return store.Run{}, fmt.Errorf("pinned native run requires an isolated Git worktree")
	}
	tried := map[string]bool{}
	if dec.Selected.Provider != "" {
		tried[dec.Selected.Provider] = true
	}
	m.rec = store.Run{
		ID:        id,
		Goal:      opts.Goal,
		State:     StateCreated,
		Agent:     dec.Selected.Agent,
		Provider:  dec.Selected.Provider,
		Model:     dec.Selected.Model,
		Workspace: ws.Root(),
		CreatedAt: time.Now().UTC(),
	}
	if err := m.Store.CreateRun(ctx, m.rec); err != nil {
		return store.Run{}, err
	}
	m.Hub.set(func(s *Snapshot) {
		*s = Snapshot{
			RunID: id, Goal: opts.Goal, ActiveGoal: opts.Goal, State: StateCreated,
			Agent: m.rec.Agent, Provider: m.rec.Provider, Model: m.rec.Model,
			Workspace: m.rec.Workspace, Started: time.Now(),
			BudgetMax:      m.Cfg.Temper.Budget.MaxCostPerTask,
			JudgeOn:        m.Cfg.Reflex.Judge.EffectiveEnabled(),
			ReflexMode:     m.Cfg.Reflex.EffectiveMode(),
			RoutingReasons: dec.Reasons,
		}
	})

	emit := func(typ, actor string, data any) {
		m.emit(ctx, typ, actor, data)
	}

	emit(event.RunCreated, "runtime", map[string]any{"goal": opts.Goal})
	emit(event.RunStarted, "runtime", map[string]any{"workspace": ws.Root()})
	if err := m.transition(ctx, StateClassified); err != nil {
		return m.rec, err
	}
	emit(event.TaskClassified, "runtime", map[string]any{"goal": opts.Goal})
	emit(event.RoutingDecided, "arbiter", dec)
	emit(event.AgentSelected, "arbiter", dec.Selected)

	if external {
		return m.startExternal(ctx, opts, ws, dec, tried, id)
	}

	prov := opts.Prov
	if prov == nil {
		var err error
		if m.rec.Provider == "" {
			if c, reasons, ok := arbiter.NextInChain(m.Cfg, tried, discovered); ok {
				m.rec.Provider = c.ID
				if m.rec.Model == "" {
					m.rec.Model = provider.DefaultModel(m.Cfg, c.ID)
				}
				tried[c.ID] = true
				dec.Selected.Provider = c.ID
				dec.Selected.Model = m.rec.Model
				dec.Reasons = append(dec.Reasons, reasons...)
				m.Hub.set(func(s *Snapshot) {
					s.Provider = c.ID
					s.Model = m.rec.Model
					s.RoutingReasons = dec.Reasons
				})
			}
		}
		prov, _, err = provider.Resolve(m.Cfg, m.rec.Provider)
		if err != nil {
			if nxt, ok := m.fallbackProvider(ctx, tried, emit); ok {
				prov = nxt
			} else {
				return m.fail(ctx, err)
			}
		}
	}
	native := agent.NewNative(prov, m.rec.Model, ws.Root(), m.Cfg.Shell.Timeout, m.shellPolicy())
	if _, err := native.Start(ctx, agent.TaskRequest{RunID: id, Prompt: opts.Goal, Workspace: ws.Root(), Model: m.rec.Model}); err != nil {
		return m.fail(ctx, err)
	}
	if err := m.transition(ctx, StatePlanned); err != nil {
		return m.rec, err
	}

	eng := reflex.NewEngine(
		m.Cfg.Reflex.Detectors.ActionCycle.Repetitions,
		m.Cfg.Reflex.Detectors.RepeatedError.Threshold,
		m.Cfg.Reflex.Detectors.TokenBurn.Threshold,
		m.Cfg.Reflex.Detectors.Stagnation.Actions,
		m.Cfg.Reflex.Detectors.Regression.Enabled,
	)
	eng.ApplyTuning(reflexTuning(m.Cfg))
	actions := recoveryActions(m.Cfg)
	ladder := reflex.NewLadder(actions)
	ladder.ApplyConfig(ladderConfig(m.Cfg))
	eval := &evaluator.Engine{
		Workdir: ws.Root(),
		Test:    m.Cfg.Evaluator.Test,
		Compile: m.Cfg.Evaluator.Compile,
		Timeout: m.Cfg.Shell.Timeout,
	}

	// Install the session before emitting AgentStarted: waiters on that
	// event call EnqueuePrompt, which requires m.sess to be non-nil.
	m.sess = &session{
		native: native, ws: ws, opts: opts, tried: tried,
		eng: eng, ladder: ladder, eval: eval,
		approve: make(chan struct{}, 1),
		mode:    m.Cfg.Reflex.EffectiveMode(),
		ledger:  &arbiter.Ledger{},
	}
	m.sess.prompts = opts.PendingPrompts

	emit(event.PlanCreated, "native", map[string]any{"plan": "execute goal with workspace tools"})
	emit(event.AgentStarted, "native", map[string]any{"id": "native"})
	m.Hub.set(func(s *Snapshot) {
		s.Sessions = []BoundSession{{
			Agent: "native", Session: id, Workspace: ws.Root(),
			Label: filepath.Base(ws.Root()), Attach: "worktree", Focus: true,
		}}
		s.FocusSession = id
		s.SessionID = id
		s.Attach = "worktree"
	})

	m.debug("routing", "agent", m.rec.Agent, "provider", m.rec.Provider, "model", m.rec.Model, "reasons", dec.Reasons)
	return m.drive(ctx)
}

func (m *Manager) Followup(ctx context.Context, text string) (store.Run, error) {
	if m.sess == nil || m.sess.native == nil {
		return m.rec, fmt.Errorf("no active session")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return m.rec, fmt.Errorf("empty follow-up")
	}
	kind := classifyTurn(m.sess.opts.Goal, text)
	same := kind != turnNew
	m.sess.opts.MaxSteps = 24
	m.sess.step = 0
	m.sess.stagnation = 0
	m.sess.phaseCompl = 0
	m.sess.phasePrompt = 0
	m.sess.thinkChars = 0
	m.sess.eng = reflex.NewEngine(
		m.Cfg.Reflex.Detectors.ActionCycle.Repetitions,
		m.Cfg.Reflex.Detectors.RepeatedError.Threshold,
		m.Cfg.Reflex.Detectors.TokenBurn.Threshold,
		m.Cfg.Reflex.Detectors.Stagnation.Actions,
		m.Cfg.Reflex.Detectors.Regression.Enabled,
	)
	m.sess.eng.ApplyTuning(reflexTuning(m.Cfg))
	m.adoptUserGoal(ctx, text, kind)
	m.Hub.set(func(s *Snapshot) {
		s.Done = false
		s.AwaitReply = false
		s.Reflex = reflex.Assessment{}
		s.RecoveryRung = ""
	})
	m.emit(ctx, event.UserMessage, "user", map[string]any{"text": text, "same_goal": same, "kind": kind})
	m.sess.native.Inject("user", text)
	m.debug("followup", "run", m.rec.ID, "kind", kind, "same_goal", same, "active", m.sess.opts.Goal)
	return m.drive(ctx)
}

func (m *Manager) adoptUserGoal(ctx context.Context, text, kind string) bool {
	if m.sess == nil || kind != turnNew {
		return false
	}
	prev := m.sess.opts.Goal
	if normalizeGoal(prev) == normalizeGoal(text) && prev != "" {
		return false
	}
	m.sess.opts.Goal = text
	m.sess.prevPass = nil
	m.sess.pending = nil
	if m.sess.sidecar != nil {
		modelOverride := false
		if caps, err := m.sess.sidecar.Capabilities(ctx); err == nil {
			modelOverride = caps.ModelOverride
		}
		m.sess.ladder = reflex.NewLadder(sidecarRecoveryCaps(m.Cfg, modelOverride))
	} else {
		m.sess.ladder = reflex.NewLadder(recoveryActions(m.Cfg))
	}
	m.sess.ladder.ApplyConfig(ladderConfig(m.Cfg))
	m.Hub.set(func(s *Snapshot) {
		if s.Goal == "" {
			s.Goal = text
		}
		s.ActiveGoal = text
		s.Reflex = reflex.Assessment{}
		s.RecoveryRung = ""
		s.PendingRecovery = ""
	})
	m.emit(ctx, event.GoalShifted, "runtime", map[string]any{"from": prev, "to": text, "kind": kind})
	m.debug("goal.shifted", "from", prev, "to", text)
	return true
}

func (m *Manager) drive(ctx context.Context) (store.Run, error) {
	s := m.sess
	opts := s.opts
	native := s.native
	ws := s.ws
	tried := s.tried
	eng := s.eng
	ladder := s.ladder
	eval := s.eval
	prevPass := s.prevPass
	workerTok, judgeTok, promptTok, complTok := s.workerTok, s.judgeTok, s.promptTok, s.complTok
	phasePrompt, phaseCompl := s.phasePrompt, s.phaseCompl
	stagnation := s.stagnation
	emit := func(typ, actor string, data any) {
		m.emit(ctx, typ, actor, data)
	}
	defer func() {
		s.native = native
		s.prevPass = prevPass
		s.workerTok, s.judgeTok, s.promptTok, s.complTok = workerTok, judgeTok, promptTok, complTok
		s.phasePrompt, s.phaseCompl = phasePrompt, phaseCompl
		s.stagnation = stagnation
		s.tried = tried
	}()

	for step := s.step + 1; step <= opts.MaxSteps; step++ {
		s.step = step
		if err := ctx.Err(); err != nil {
			return m.cancel(ctx)
		}
		if err := m.transition(ctx, StateExecuting); err != nil {
			return m.rec, err
		}
		m.Hub.set(func(s *Snapshot) { s.Step = step })

		emit(event.ModelCalled, "native", map[string]any{"model": m.rec.Model, "provider": m.rec.Provider})
		m.debug("model.generate", "step", step, "model", m.rec.Model, "provider", m.rec.Provider)
		stepStart := time.Now()
		res := native.Step(ctx)
		stepLatency := time.Since(stepStart)
		promptTok += res.Usage.PromptTokens
		complTok += res.Usage.CompletionTokens
		phasePrompt += res.Usage.PromptTokens
		phaseCompl += res.Usage.CompletionTokens
		workerTok = promptTok + complTok
		if s.ledger != nil {
			provID := m.rec.Provider
			if provID == "" && s.opts.Prov != nil {
				provID = s.opts.Prov.ID()
			}
			s.ledger.Observe(provID, m.rec.Model, res.Usage.PromptTokens, res.Usage.CompletionTokens, stepLatency, res.Err)
		}
		cost := m.ledgerCost(s.ledger, judgeTok)
		m.Hub.set(func(s *Snapshot) {
			s.TokensWorker = workerTok
			s.TokensPrompt = promptTok
			s.TokensCompletion = complTok
			s.BudgetUsed = cost
		})
		if res.Err != nil {
			emit(event.ModelCompleted, "provider", map[string]any{"error": res.Err.Error()})
			m.debug("model.error", "step", step, "err", res.Err.Error(), "in", res.Usage.PromptTokens, "out", res.Usage.CompletionTokens)
			if opts.Prov == nil && provider.Retryable(res.Err) {
				if nxt, ok := m.fallbackProvider(ctx, tried, emit); ok {
					m.debug("provider.fallback", "provider", m.rec.Provider, "model", m.rec.Model)
					native = agent.NewNative(nxt, m.rec.Model, ws.Root(), m.Cfg.Shell.Timeout, m.shellPolicy())
					if _, err := native.Start(ctx, agent.TaskRequest{RunID: m.rec.ID, Prompt: opts.Goal, Workspace: ws.Root(), Model: m.rec.Model}); err != nil {
						return m.fail(ctx, err)
					}
					continue
				}
			}
			return m.fail(ctx, res.Err)
		}
		emit(event.ModelCompleted, "native", map[string]any{
			"tokens": res.Usage, "tool_calls": len(res.ToolCalls),
			"content": clip(res.Content, 8000),
		})
		m.debug("model.completed", "step", step, "in", res.Usage.PromptTokens, "out", res.Usage.CompletionTokens, "tools", len(res.ToolCalls), "done", res.Done)

		var actionNorms []string
		var errFPs []string
		exploratory := false
		for _, tc := range res.ToolCalls {
			emit(event.ToolRequested, "native", map[string]any{"tool": tc.Name, "args": clip(tc.Arguments, 400)})
			m.debug("tool.request", "tool", tc.Name, "args", clip(tc.Arguments, 240))
			actionNorms = append(actionNorms, reflex.NormalizeAction(tc.Name, tc.Arguments))
			if reflex.IsExploratory(tc.Name, tc.Arguments) {
				exploratory = true
			}
		}
		for _, out := range res.ToolOut {
			payload := map[string]any{"tool": out.Name, "ms": out.Duration.Milliseconds()}
			if out.Err != "" {
				payload["error"] = out.Err
				fp := reflex.FingerprintError(out.Err)
				errFPs = append(errFPs, fp)
				m.debug("tool.result", "tool", out.Name, "ms", out.Duration.Milliseconds(), "err", out.Err)
			} else {
				payload["output"] = clip(out.Output, 400)
				m.debug("tool.result", "tool", out.Name, "ms", out.Duration.Milliseconds(), "out", clip(out.Output, 240))
			}
			emit(event.ToolCompleted, "native", payload)
			for _, f := range out.Files {
				emit(event.FileModified, "native", map[string]any{"path": f})
			}
		}

		if err := m.transition(ctx, StateEvaluating); err != nil {
			return m.rec, err
		}
		var evals []evaluator.Result
		if eval.Test != "" || eval.Compile != "" {
			evals = eval.RunAll(ctx)
			for _, ev := range evals {
				id, _ := m.Arts.Put([]byte(agent.RedactSecrets(ev.Output, m.Cfg.Shell.Secrets)))
				kind := event.TestExecuted
				if ev.Kind == "compile" {
					kind = event.CompileExecuted
				}
				emit(kind, "evaluator", map[string]any{
					"command": ev.Command, "passed": ev.Passed, "artifact": id, "ms": ev.Duration.Milliseconds(),
				})
			}
			emit(event.EvaluationCompleted, "evaluator", map[string]any{"passed": evaluator.AllPassed(evals)})
		}

		diff, _ := ws.Status()
		meaningful := strings.TrimSpace(diff) != ""
		stepHash := ""
		if meaningful {
			stagnation = 0
			if hash, err := ws.Checkpoint(fmt.Sprintf("temper %s step %d", m.rec.ID, step)); err == nil && hash != "" {
				stepHash = hash
				emit(event.CheckpointCreated, "workspace", map[string]any{"hash": hash})
			}
		} else if exploratory {
			stagnation = 0
		} else {
			stagnation++
		}
		var passed *bool
		if len(evals) > 0 {
			p := evaluator.AllPassed(evals)
			passed = &p
		}
		repoHash := ""
		if strings.TrimSpace(diff) != "" {
			// Hash status plus content: bare filenames repeat whenever
			// one file is iterated on, which is work, not stagnation.
			content, _ := ws.Diff()
			repoHash = reflex.Fingerprint(diff + "\n" + content)
		}
		evalFP := ""
		if len(evals) > 0 {
			var b strings.Builder
			for _, ev := range evals {
				fmt.Fprintf(&b, "%s|%t|%s;", ev.Kind, ev.Passed, ev.Output)
			}
			evalFP = reflex.FingerprintError(b.String())
		}
		var writes []reflex.FileWrite
		for _, out := range res.ToolOut {
			for _, f := range out.Files {
				if h, ok := hashWorkspaceFile(ws.Root(), f); ok {
					writes = append(writes, reflex.FileWrite{Path: f, Hash: h})
				}
			}
		}
		assess := eng.Assess(reflex.Signals{
			Actions:          actionNorms,
			Errors:           errFPs,
			Tokens:           phaseCompl,
			TokenBurn:        m.Cfg.Reflex.Detectors.TokenBurn.Threshold,
			PromptTokens:     res.Usage.PromptTokens,
			CompletionTokens: phaseCompl,
			EvalPassed:       passed,
			PrevEvalPass:     prevPass,
			Meaningful:       meaningful,
			Exploratory:      exploratory,
			StagnationN:      stagnation,
			Step:             step,
			ThinkOnly:        len(res.ToolCalls) == 0,
			ThinkChars:       len(res.Content),
			RepoHash:         repoHash,
			EvalFingerprint:  evalFP,
			CostUSD:          m.costOf(),
			Writes:           writes,
		})
		if passed != nil {
			prevPass = passed
		}
		for _, n := range actionNorms {
			eng.ObserveAction(n)
		}
		for _, fp := range errFPs {
			eng.ObserveError(fp)
		}

		assess, judgeUsed, n := m.applyJudge(ctx, assess, workerTok, fmt.Sprintf("%v", passed))
		judgeTok += n

		emit(event.ProgressEvaluated, "reflex", map[string]any{
			"state": assess.State, "score": assess.Score, "reasons": assess.Reasons, "judge": judgeUsed,
		})
		m.debug("reflex.assess", "step", step, "state", assess.State, "score", assess.Score, "reasons", assess.Reasons,
			"judge", judgeUsed, "explore", exploratory, "meaningful", meaningful, "stagnation", stagnation,
			"in", res.Usage.PromptTokens, "out", res.Usage.CompletionTokens)
		m.Hub.set(func(s *Snapshot) {
			s.Reflex = assess
			s.Progress = assess.Score
			s.LastEvalSeq = m.seq
			s.TokensJudge = judgeTok
		})

		// Score any pending recovery before branching so every
		// assessment (including Looping/Stalled) ticks its window.
		m.scorePendingOutcome(ctx, assess.State, false)
		switch assess.State {
		case reflex.Complete:
			return m.complete(ctx, evaluator.AllPassed(evals))
		case reflex.Progressing:
			ladder.NoteProgress()
			// Only progressing steps with no failing evaluation promote
			// the rollback target.
			if stepHash != "" && (passed == nil || *passed) {
				s.lastCheckpoint = stepHash
			}
		case reflex.Uncertain:
			// Uncertain is not failure. Keep going, or accept a final answer
			// when the model stopped and no evaluator is configured.
			m.debug("reflex.uncertain", "step", step, "continue", true)
		case reflex.Looping, reflex.Regressing, reflex.Stalled:
			if assess.State == reflex.Looping {
				emit(event.LoopDetected, "reflex", assess)
				m.Hub.set(func(s *Snapshot) { s.LastLoopSeq = m.seq })
			}
			if assess.State == reflex.Stalled {
				emit(event.StagnationDetected, "reflex", assess)
			}
			if assess.State == reflex.Regressing {
				emit(event.RegressionDetected, "reflex", assess)
			}
			// Off mode observes but never intervenes.
			if m.mode() == config.ReflexOff {
				m.debug("reflex.off", "step", step, "state", assess.State)
				break
			}
			if d := ladder.Cooldown(); d > 0 {
				emit(event.RecoveryDeferred, "reflex", map[string]any{
					"cooldown_ms": d.Milliseconds(), "state": string(assess.State),
				})
				m.debug("reflex.deferred", "step", step, "cooldown_ms", d.Milliseconds())
				break
			}
			action, ok, why := ladder.NextFor(assess, m.recoveryStats(ctx))
			if !ok {
				return m.fail(ctx, fmt.Errorf("recovery exhausted"))
			}
			if err := m.transition(ctx, StateRecovering); err != nil {
				return m.rec, err
			}
			s.native = native
			if err := m.offerRecovery(ctx, action, assess, why, emit); err != nil {
				return m.rec, err
			}
			if m.sess.pending != nil {
				if err := m.waitApprove(ctx, nil); err != nil {
					return m.cancel(ctx)
				}
				if err := m.applyPending(ctx, emit); err != nil {
					return m.rec, err
				}
			}
		}

		if m.costOf() >= m.Cfg.Temper.Budget.MaxCostPerTask && m.Cfg.Temper.Budget.MaxCostPerTask > 0 {
			return m.fail(ctx, fmt.Errorf("budget exceeded"))
		}
		if res.Done && eval.Test == "" && eval.Compile == "" {
			switch assess.State {
			case reflex.Progressing, reflex.Uncertain, reflex.Complete:
				return m.complete(ctx, false)
			}
		}
	}
	return m.fail(ctx, fmt.Errorf("max steps exceeded"))
}

func (m *Manager) fallbackProvider(ctx context.Context, tried map[string]bool, emit func(string, string, any)) (provider.Provider, bool) {
	st := provider.Discover(ctx, m.Cfg)
	c, reasons, ok := arbiter.NextInChain(m.Cfg, tried, st)
	if !ok {
		return nil, false
	}
	tried[c.ID] = true
	p, err := provider.FromConfig(m.Cfg, c.ID)
	if err != nil {
		return nil, false
	}
	model := m.rec.Model
	if names, err := provider.ModelNames(ctx, m.Cfg, c.ID); err == nil && len(names) > 0 {
		found := false
		for _, n := range names {
			if n == model {
				found = true
				break
			}
		}
		if !found {
			model = names[0]
		}
	} else {
		model = provider.DefaultModel(m.Cfg, c.ID)
	}
	m.rec.Provider = c.ID
	m.rec.Model = model
	m.Hub.set(func(s *Snapshot) { s.Provider = c.ID; s.Model = model; s.RoutingReasons = reasons })
	_ = m.Store.UpdateRun(ctx, m.rec)
	data := map[string]any{
		"selected": map[string]string{"provider": c.ID, "model": model},
		"reasons":  append([]string{"fallback after provider error"}, reasons...),
	}
	if m.sess != nil && m.sess.ledger != nil {
		data["accounting"] = m.sess.ledger.Summary()
	}
	emit(event.RoutingDecided, "arbiter", data)
	emit(event.AgentSelected, "arbiter", map[string]any{"provider": c.ID, "model": model})
	return p, true
}

func (m *Manager) Load(ctx context.Context, id string) (store.Run, []event.Event, error) {
	r, err := m.Store.GetRun(ctx, id)
	if err != nil {
		return store.Run{}, nil, err
	}
	evs, err := m.Store.ListEvents(ctx, id)
	return r, evs, err
}

// prepareWorkspace isolates the run worktree on the task branch. Branch
// strategy: explicit opts.Branch wins, else Prefix+runID. Base resolution:
// explicit opts.BaseBranch, else configured workspace.base_branch, else the
// auto-resolved remote default (see workspace.ResolveBase).
func (m *Manager) prepareWorkspace(ws *workspace.Manager, id string, opts Options) error {
	ws.Prefix = m.Cfg.Workspace.BranchPrefix
	base := opts.BaseBranch
	if strings.TrimSpace(base) == "" {
		base = m.Cfg.Workspace.BaseBranch
	}
	return ws.PrepareBranch(id, opts.Branch, base)
}

// RecordEvent appends one event to an existing run's stream. CLI lifecycle
// commands (pr, archive, workspace) use it; the drive loop uses emit.
func (m *Manager) RecordEvent(ctx context.Context, runID, typ, actor string, data any) error {
	seq, err := m.Store.NextSequence(ctx, runID)
	if err != nil {
		return err
	}
	return m.Store.AppendEvent(ctx, event.Event{
		ID:        fmt.Sprintf("%s-%d", runID, seq),
		RunID:     runID,
		Sequence:  seq,
		Type:      typ,
		Timestamp: time.Now().UTC(),
		Actor:     actor,
		Data:      store.Encode(data),
	})
}

func (m *Manager) Hydrate(r store.Run, evs []event.Event) {
	s := Snapshot{
		RunID: r.ID, Goal: r.Goal, State: r.State, Agent: r.Agent, Provider: r.Provider, Model: r.Model,
		Workspace: r.Workspace, Events: evs, Started: r.CreatedAt, Done: terminal(r.State), Verified: r.Verified,
		BudgetMax: m.Cfg.Temper.Budget.MaxCostPerTask,
		JudgeOn:   m.Cfg.Reflex.Judge.EffectiveEnabled(),
	}
	ledger := &arbiter.Ledger{}
	var called struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	for _, ev := range evs {
		switch ev.Type {
		case event.ModelCalled:
			_ = json.Unmarshal(ev.Data, &called)
		case event.ModelCompleted:
			var d struct {
				Tokens provider.Usage `json:"tokens"`
			}
			if json.Unmarshal(ev.Data, &d) == nil {
				s.TokensPrompt += d.Tokens.PromptTokens
				s.TokensCompletion += d.Tokens.CompletionTokens
				s.TokensWorker = s.TokensPrompt + s.TokensCompletion
				if d.Tokens.PromptTokens+d.Tokens.CompletionTokens > 0 {
					ledger.Observe(called.Provider, called.Model, d.Tokens.PromptTokens, d.Tokens.CompletionTokens, 0, nil)
				}
			}
		case event.RunCompleted:
			var d struct {
				Verified bool `json:"verified"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			s.Verified = d.Verified
		case event.ProgressEvaluated:
			s.LastEvalSeq = ev.Sequence
			var a reflex.Assessment
			_ = json.Unmarshal(ev.Data, &a)
			if a.State != "" {
				s.Reflex = a
				s.Progress = a.Score
			}
		case event.LoopDetected:
			s.LastLoopSeq = ev.Sequence
		case event.RecoveryStarted:
			var d struct {
				Action string `json:"action"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			s.RecoveryRung = d.Action
		case event.PromptQueued:
			s.PendingPrompts++
		case event.PromptDelivered:
			if s.PendingPrompts > 0 {
				s.PendingPrompts--
			}
		case event.PromptDraft:
			var d struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			s.Draft = d.Text
		}
	}
	s.BudgetUsed = m.ledgerCost(ledger, s.TokensJudge)
	s.CostEstimate = ledgerEstimate(ledger)
	m.Hub.set(func(cur *Snapshot) { *cur = s })
}

func (m *Manager) emit(ctx context.Context, typ, actor string, data any) {
	m.seqMu.Lock()
	m.seq++
	seq := m.seq
	m.seqMu.Unlock()
	ev := event.Event{
		ID:        fmt.Sprintf("%s-%d", m.rec.ID, seq),
		RunID:     m.rec.ID,
		Sequence:  seq,
		Type:      typ,
		Timestamp: time.Now().UTC(),
		Actor:     actor,
		Data:      json.RawMessage(agent.RedactSecrets(string(store.Encode(data)), m.Cfg.Shell.Secrets)),
	}
	if err := m.Store.AppendEvent(ctx, ev); err != nil {
		m.Log.Error("append event", "err", err, "type", typ)
	}
	m.Hub.set(func(s *Snapshot) {
		s.Events = append(s.Events, ev)
		s.State = m.rec.State
	})
}

// seqNow returns the current event sequence number under the same lock
// emit uses, so snapshot fields never read a torn counter.
func (m *Manager) seqNow() uint64 {
	m.seqMu.Lock()
	defer m.seqMu.Unlock()
	return m.seq
}

func (m *Manager) transition(ctx context.Context, state string) error {
	prev := m.rec.State
	m.rec.State = state
	m.Hub.set(func(s *Snapshot) { s.State = state })
	if prev != state {
		m.debug("state", "from", prev, "to", state)
	}
	return m.Store.UpdateRun(ctx, m.rec)
}

func (m *Manager) ensureState(ctx context.Context, state string) error {
	if m.rec.State == state {
		return nil
	}
	return m.transition(ctx, state)
}

func (m *Manager) complete(ctx context.Context, verified bool) (store.Run, error) {
	m.scorePendingOutcome(ctx, reflex.Complete, true)
	m.rec.Verified = verified
	m.emit(ctx, event.RunCompleted, "runtime", map[string]any{"state": StateCompleted, "verified": verified})
	_ = m.transition(ctx, StateCompleted)
	m.Hub.set(func(s *Snapshot) {
		s.Done = true
		s.Progress = 1
		s.Verified = verified
		s.AwaitReply = m.sess != nil && m.sess.native != nil
	})
	return m.rec, nil
}

func (m *Manager) fail(ctx context.Context, err error) (store.Run, error) {
	m.scorePendingOutcome(ctx, reflex.Uncertain, true)
	m.emit(ctx, event.RunFailed, "runtime", map[string]any{"error": err.Error()})
	_ = m.transition(ctx, StateFailed)
	m.Hub.set(func(s *Snapshot) {
		s.Done = true
		s.Err = err.Error()
		s.AwaitReply = m.sess != nil && m.sess.native != nil
	})
	return m.rec, err
}

func (m *Manager) cancel(ctx context.Context) (store.Run, error) {
	m.scorePendingOutcome(ctx, reflex.Uncertain, true)
	m.emit(ctx, event.RunCancelled, "runtime", map[string]any{})
	_ = m.transition(ctx, StateCancelled)
	m.Hub.set(func(s *Snapshot) { s.Done = true; s.Err = "cancelled" })
	return m.rec, context.Canceled
}

func (m *Manager) applyJudge(ctx context.Context, assess reflex.Assessment, workerTok int, evalNote string) (reflex.Assessment, bool, int) {
	j := m.Cfg.Reflex.Judge
	if assess.State != reflex.Uncertain {
		return assess, false, 0
	}
	if !j.EffectiveEnabled() {
		m.debug("judge.skip", "reason", "disabled")
		return assess, false, 0
	}
	if strings.TrimSpace(j.Model) == "" {
		m.debug("judge.skip", "reason", "no judge model")
		return assess, false, 0
	}
	if j.AutoPull {
		if err := reflex.EnsureOllamaModel(ctx, j.Endpoint, j.Model); err != nil {
			m.debug("judge.pull", "err", err.Error(), "model", j.Model)
		}
	}
	m.debug("judge.call", "model", j.Model, "endpoint", j.Endpoint)
	jr := reflex.InvokeJudge(ctx, j.Endpoint, j.Model, reflex.JudgeInput{
		Events:   m.eventDigest(),
		Tokens:   workerTok,
		Cost:     m.costOf(),
		EvalNote: evalNote,
	})
	n := jr.Usage.PromptTokens + jr.Usage.CompletionTokens
	m.Hub.set(func(s *Snapshot) {
		s.TokensJudge += n
		s.JudgeUsed = jr.Used
		s.JudgeOn = true
	})
	if jr.Used && jr.Err == nil {
		assess = jr.Assessment
		if len(assess.Reasons) == 0 {
			assess.Reasons = []string{"judge"}
		}
		return assess, true, n
	}
	if jr.Err != nil {
		m.debug("judge.error", "err", jr.Err.Error())
		m.emit(ctx, event.JudgeFailed, "reflex", map[string]any{
			"kind": reflex.JudgeFailureKind(jr), "model": j.Model, "err": jr.Err.Error(),
		})
	}
	return assess, false, n
}

func (m *Manager) eventDigest() string {
	snap := m.Hub.Get()
	var b strings.Builder
	start := 0
	if len(snap.Events) > 40 {
		start = len(snap.Events) - 40
	}
	for _, ev := range snap.Events[start:] {
		fmt.Fprintf(&b, "%d %s %s\n", ev.Sequence, ev.Type, clip(string(ev.Data), 120))
	}
	return b.String()
}

func recoveryActions(cfg config.Config) []string {
	return filterRecovery(cfg, false, true)
}

// reflexTuning maps configured detector knobs onto the engine. Config values
// are fully defaulted by config.Defaults, so ApplyTuning assigns directly.
func reflexTuning(cfg config.Config) reflex.DetectorTuning {
	d := cfg.Reflex.Detectors
	return reflex.DetectorTuning{
		RepoStagnation:  d.RepoStagnation.Actions,
		TestStagnation:  d.TestStagnation.Threshold,
		CostBurnUSD:     d.CostBurn.USD,
		PlanWithoutExec: d.PlanWithoutExec.Actions,
		EditOscillation: d.EditOscillation.Enabled,
	}
}

// hashWorkspaceFile returns a short content hash for oscillation detection.
// It reports false for missing, unreadable, or oversized files.
func hashWorkspaceFile(root, path string) (string, bool) {
	p := path
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) > 1<<20 {
		return "", false
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8]), true
}

func sidecarRecovery(cfg config.Config) []string {
	return filterRecovery(cfg, true, false)
}

// sidecarRecoveryCaps keeps switch_model when the sidecar can honor ModelOverride.
func sidecarRecoveryCaps(cfg config.Config, modelOverride bool) []string {
	return filterRecovery(cfg, true, modelOverride)
}

func filterRecovery(cfg config.Config, sidecar bool, modelOverride bool) []string {
	var out []string
	for _, s := range cfg.Reflex.Recovery {
		if sidecar && s.Action == "switch_model" && !modelOverride {
			continue
		}
		// Rollback and fork need run checkpoints, which only the native
		// loop records today.
		if sidecar && (s.Action == "rollback" || s.Action == "fork") {
			continue
		}
		out = append(out, s.Action)
	}
	return out
}

// ladderConfig maps configured attempt limits and backoff onto the ladder.
func ladderConfig(cfg config.Config) reflex.LadderConfig {
	caps := map[string]int{}
	for _, s := range cfg.Reflex.Recovery {
		n := s.MaxAttempts
		if n <= 0 {
			n = 1
		}
		if prev, ok := caps[s.Action]; !ok || n > prev {
			caps[s.Action] = n
		}
	}
	backoffMax := time.Duration(cfg.Reflex.RecoveryBackoffSeconds) * time.Second * 8
	return reflex.LadderConfig{
		MaxEach:     1,
		Caps:        caps,
		MaxTotal:    cfg.Reflex.RecoveryMaxAttempts,
		BackoffBase: time.Duration(cfg.Reflex.RecoveryBackoffSeconds) * time.Second,
		BackoffMax:  backoffMax,
	}
}

func recoveryPrompt(action, goal string, a reflex.Assessment) string {
	prompt := fmt.Sprintf("Reflex %s (%s). Reasons: %s. Action: %s. Re-anchor on goal: %s",
		a.State, strings.Join(a.Reasons, ", "), strings.Join(a.Reasons, ", "), action, goal)
	switch {
	case strings.HasPrefix(a.Family, "discover:"):
		topic := strings.TrimPrefix(a.Family, "discover:")
		prompt += fmt.Sprintf(
			" The %s MCP server is not reachable in this session — stop retrying "+
				"tool_search/tool_call for it. Ask the user to run "+
				"`hermes mcp login %s` (to authenticate) and restart the session "+
				"(or run /reload-mcp) so the %s tools load, then continue.",
			topic, topic, topic)
	case action == "critic":
		prompt += " Critic mode: diagnose the last failed approach, name what not to repeat, then take one concrete different action."
	case action == "replan":
		prompt += " Compact failed attempts into a short plan, then execute the next smallest verifiable step."
	case action == "rollback":
		prompt += " The workspace was reset to the last checkpoint. Do not replay the reverted steps."
	case action == "fork":
		prompt += " The failed attempt is preserved on its branch and the workspace was reset. Take a different approach, not a variation of the last one."
	}
	return prompt
}

// costOf prices the run's accumulated ledger entries at their own
// provider/model rates, plus judge tokens at the judge model's rate.
// costOf prices the session ledger at each entry's provider/model rate,
// plus judge tokens at the judge model's rate. Call only outside Hub.set:
// it reads Hub state and Hub.set holds the exclusive lock.
func (m *Manager) costOf() float64 {
	if m.sess == nil || m.sess.ledger == nil {
		return 0
	}
	return m.ledgerCost(m.sess.ledger, m.Hub.Get().TokensJudge)
}

func (m *Manager) ledgerCost(l *arbiter.Ledger, judgeTok int) float64 {
	total := 0.0
	for _, ns := range l.Summary() {
		total += ns.Cost
	}
	if judgeTok > 0 {
		j := m.Cfg.Reflex.Judge
		total += arbiter.CostUSD(judgeTok, 0, arbiter.PriceFor("ollama", j.Model))
	}
	return total
}

func (m *Manager) debug(msg string, args ...any) {
	if m.Log != nil {
		m.Log.Debug(msg, args...)
	}
}

func terminal(state string) bool {
	return state == StateCompleted || state == StateFailed || state == StateCancelled
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func shortHash(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

func newID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func ledgerEstimate(l *arbiter.Ledger) bool {
	for _, ns := range l.Summary() {
		if ns.Estimate {
			return true
		}
	}
	return false
}

// shellPolicy projects the shell config onto the native tools and
// records each decision as a shell.decision event.
func (m *Manager) shellPolicy() agent.ShellPolicy {
	return agent.ShellPolicy{
		Policy:   m.Cfg.Shell.Policy,
		Allow:    m.Cfg.Shell.Allow,
		Deny:     m.Cfg.Shell.Deny,
		EnvAllow: m.Cfg.Shell.EnvAllow,
		Secrets:  m.Cfg.Shell.Secrets,
		OnDecide: func(command, decision string) {
			m.emit(context.Background(), event.ShellDecision, "shell", map[string]any{
				"command": agent.RedactSecrets(command, m.Cfg.Shell.Secrets), "decision": decision,
			})
		},
		OnAsk: func(ctx context.Context, command string) bool {
			_ = m.transition(ctx, StateWaitingHuman)
			m.emit(ctx, event.ShellDecision, "shell", map[string]any{
				"command": agent.RedactSecrets(command, m.Cfg.Shell.Secrets), "decision": "ask",
			})
			for {
				select {
				case <-m.sess.approve:
					return true
				case <-ctx.Done():
					return false
				case <-time.After(200 * time.Millisecond):
					// waitApprove-style poll: an approval posted to the
					// buffered channel is consumed here, exactly as
					// recovery approval is.
				}
			}
		},
	}
}
