package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Vala-Claims/temper/internal/term"
)

// OMP supervises the omp CLI as a Temper sidecar.
//
// Surfaces (inferred from osp/opencode patterns):
//   - launch:  `omp --prompt "<seed>"` or `omp --resume <id> --prompt "<seed>"`
//   - poll:    `omp session list --format json` + `omp session export --session-id <id> --format json`
//              with session-file fallback under OMP_HOME / ~/.omp/sessions
//   - inject:  TUI typing when a pty is owned, else `omp --resume <id> --print "<prompt>"`
// Headless auth is handled via agent.db env (buildEnv) when the CLI reads it.
type OMP struct {
	Command  string
	Spawn    bool
	LookPath LookPathFunc
	Exec     ExecFunc
	OpenTerm OpenTermFunc
	TypeTerm TypeTermFunc
	Now      func() time.Time
	// SessionsRoot overrides the sessions directory for tests.
	SessionsRoot string

	term *term.Handle

	mu        sync.Mutex
	bin       string
	workspace string
	sessionID string
	seenIDs   map[string]bool
	argv      []string
	started   time.Time
	queue     []Ingest
	exportCur ompCursor
	snapOnce  sync.Once
	snapDone  chan struct{}
}

type ompCursor struct {
	n int
}

// NewOMP constructs an OMP sidecar. command defaults to "omp".
func NewOMP(command string, spawn bool) *OMP {
	if command == "" {
		command = "omp"
	}
	return &OMP{
		Command:  command,
		Spawn:    spawn,
		LookPath: exec.LookPath,
		Exec:     defaultExec,
		OpenTerm: term.Open,
		Now:      time.Now,
		seenIDs:  map[string]bool{},
		snapDone: make(chan struct{}),
	}
}

func (o *OMP) ID() string { return "omp" }

func (o *OMP) Capabilities(context.Context) (Capabilities, error) {
	return Capabilities{ToolCalls: true, Resume: true, ModelOverride: true}, nil
}

func (o *OMP) Start(_ context.Context, req TaskRequest) (Session, error) {
	look := o.LookPath
	if look == nil {
		look = exec.LookPath
	}
	bin, err := look(o.Command)
	if err != nil {
		return Session{}, fmt.Errorf("omp not on PATH: %w", err)
	}
	o.mu.Lock()
	o.bin = bin
	o.mu.Unlock()
	o.workspace = req.Workspace
	if o.workspace == "" {
		o.workspace, _ = os.Getwd()
	}
	if req.Session != "" {
		o.Bind(req.Session)
	}
	o.started = o.now()
	o.argv = ompLaunchArgs(req.Prompt, req.Session, req.Model)
	o.beginSnapshot()
	if o.Spawn {
		open := o.OpenTerm
		if open == nil {
			open = term.Open
		}
		handle, err := open(o.argv, o.workspace)
		if err != nil {
			return Session{}, err
		}
		o.term = handle
		if o.TypeTerm == nil && handle.CanType() {
			o.TypeTerm = handle.Type
		}
	}
	return Session{ID: req.RunID}, nil
}

func (o *OMP) LaunchArgs() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.argv...)
}

func (o *OMP) LaunchLine() string {
	return term.CommandLine(o.LaunchArgs(), o.workspace)
}

func ompLaunchArgs(seed, session, model string) []string {
	seed = strings.TrimSpace(seed)
	session = strings.TrimSpace(session)
	model = strings.TrimSpace(model)
	if session != "" {
		args := []string{"omp", "--resume", session}
		if model != "" {
			args = append(args, "--model", model)
		}
		if seed != "" {
			args = append(args, "--prompt", seed)
		}
		return args
	}
	args := []string{"omp"}
	if model != "" {
		args = append(args, "--model", model)
	}
	if seed != "" {
		args = append(args, "--prompt", seed)
	}
	return args
}

func (o *OMP) Resume(_ context.Context, id string) (Session, error) {
	if id != "" {
		o.Bind(id)
	}
	return Session{ID: o.SessionID()}, nil
}

func (o *OMP) Interrupt(context.Context, string) error {
	if o.TypeTerm != nil {
		return o.TypeTerm("\x03")
	}
	if o.term != nil && o.term.CanType() {
		return o.term.Type("\x03")
	}
	return nil
}

func (o *OMP) Events(context.Context, string) (<-chan Event, error) {
	return nil, fmt.Errorf("use Poll")
}

func (o *OMP) SessionID() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.sessionID
}

func (o *OMP) Workspace() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.workspace
}

func (o *OMP) Bind(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sessionID = id
}

func (o *OMP) beginSnapshot() {
	if o.snapDone == nil {
		o.snapDone = make(chan struct{})
	}
	go func() {
		defer o.snapOnce.Do(func() { close(o.snapDone) })
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		_ = o.snapshotIDs(ctx)
	}()
}

func (o *OMP) waitSnapshot(ctx context.Context) {
	if o.snapDone == nil {
		return
	}
	select {
	case <-ctx.Done():
	case <-o.snapDone:
	}
}

func (o *OMP) Discover(ctx context.Context) (string, bool) {
	if id := o.SessionID(); id != "" {
		return id, true
	}
	o.waitSnapshot(ctx)
	ids, err := o.listSessions(ctx)
	if err != nil {
		return "", false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	id, ok := pickOMPUnseen(ids, o.seenIDs)
	if !ok {
		return "", false
	}
	o.sessionID = id
	o.seenIDs[id] = true
	return id, true
}

func (o *OMP) Inject(ctx context.Context, prompt string) error {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return fmt.Errorf("empty recovery prompt")
	}
	if o.TypeTerm != nil {
		return o.TypeTerm(prompt)
	}
	if o.term != nil && o.term.CanType() {
		return o.term.Type(prompt)
	}
	id := o.SessionID()
	if id == "" {
		var ok bool
		id, ok = o.Discover(ctx)
		if !ok {
			return fmt.Errorf("omp session not bound yet")
		}
	}
	// Prefer headless resume; handles auth via agent.db / env.
	_, err := o.run(ctx, o.bin, "--resume", id, "--print", prompt)
	return err
}

func (o *OMP) Queue(ings ...Ingest) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.queue = append(o.queue, ings...)
}

func (o *OMP) Poll(ctx context.Context) ([]Ingest, error) {
	if o.SessionID() == "" {
		o.Discover(ctx)
	}
	id := o.SessionID()
	o.mu.Lock()
	queued := o.queue
	o.queue = nil
	o.mu.Unlock()
	if id == "" && len(queued) == 0 {
		return queued, nil
	}
	out := append([]Ingest(nil), queued...)
	if id == "" {
		return out, nil
	}
	msgs, err := o.pollMessages(ctx, id)
	if err != nil {
		return out, err
	}
	return append(out, msgs...), nil
}

func (o *OMP) snapshotIDs(ctx context.Context) error {
	ids, err := o.listSessions(ctx)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.seenIDs == nil {
		o.seenIDs = map[string]bool{}
	}
	for _, id := range ids {
		o.seenIDs[id] = true
	}
	return nil
}

func (o *OMP) listSessions(ctx context.Context) ([]string, error) {
	// Try CLI first.
	out, err := o.run(ctx, o.bin, "session", "list", "--format", "json", "--limit", "20")
	if err == nil {
		if ids := parseOMPSessionIDs(out); len(ids) > 0 {
			return ids, nil
		}
	}
	// Fallback to session file discovery (headless).
	if ids, ferr := o.listSessionsFromDir(); len(ids) > 0 {
		return ids, nil
	} else if ferr == nil && err == nil {
		return ids, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, nil
}

func (o *OMP) listSessionsFromDir() ([]string, error) {
	root := o.sessionsRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() {
			ids = append(ids, e.Name())
			continue
		}
		name := e.Name()
		// Support flat jsonl files: <id>.jsonl
		if strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".json") {
			ids = append(ids, strings.TrimSuffix(strings.TrimSuffix(name, ".jsonl"), ".json"))
		}
	}
	return ids, nil
}

func (o *OMP) pollMessages(ctx context.Context, id string) ([]Ingest, error) {
	// Try session file first (cheapest, works headless).
	if path := o.sessionLogPath(id); path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			o.mu.Lock()
			cur := o.exportCur
			o.mu.Unlock()
			evs, next := parseOMPExport(string(raw), cur)
			o.mu.Lock()
			o.exportCur = next
			o.mu.Unlock()
			return evs, nil
		}
	}
	out, err := o.run(ctx, o.bin, "session", "export", "--session-id", id, "--format", "json")
	if err != nil {
		// Try alternate export shape.
		out2, err2 := o.run(ctx, o.bin, "export", id)
		if err2 != nil {
			return nil, err
		}
		out = out2
	}
	o.mu.Lock()
	cur := o.exportCur
	o.mu.Unlock()
	evs, next := parseOMPExport(out, cur)
	o.mu.Lock()
	o.exportCur = next
	o.mu.Unlock()
	return evs, nil
}

func (o *OMP) sessionLogPath(id string) string {
	root := o.sessionsRoot()
	// Common layouts: sessions/<id>/session.jsonl or sessions/<id>.jsonl
	candidates := []string{
		filepath.Join(root, id, "session.jsonl"),
		filepath.Join(root, id, "session.json"),
		filepath.Join(root, id+".jsonl"),
		filepath.Join(root, id+".json"),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func (o *OMP) sessionsRoot() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.SessionsRoot != "" {
		return o.SessionsRoot
	}
	return ompSessionsRoot()
}

func ompSessionsRoot() string {
	if d := strings.TrimSpace(os.Getenv("OMP_HOME")); d != "" {
		return filepath.Join(d, "sessions")
	}
	if d := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); d != "" {
		return filepath.Join(d, "omp", "sessions")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".omp", "sessions")
	}
	return filepath.Join(home, ".omp", "sessions")
}

func (o *OMP) run(ctx context.Context, name string, args ...string) (string, error) {
	fn := o.Exec
	if fn == nil {
		fn = defaultExec
	}
	if name == "" {
		name = o.Command
	}
	return fn(ctx, name, args)
}

func (o *OMP) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}
