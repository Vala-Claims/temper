package vcto

import (
	"context"
	"fmt"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/workspace"
)

// prWorktreeRetention is how long an idle isolated worktree may sit before
// the dispatch pass prunes it. It must comfortably exceed the longest live
// claim: reservations lease for 1h and (since VAL-5032) sandboxed runs are
// bounded host-side at 20m, so 2h cannot race a live run — and the keep
// callback below additionally protects any run still marked executing.
const prWorktreeRetention = 2 * time.Hour

// pruneStalePRWorktrees deletes orphaned and stale isolated worktrees under
// the operator checkout so unattended operation does not accumulate them
// (hundreds were observed on the runner). It is best-effort maintenance:
// failures are reported on Stderr and never fail the dispatch pass. A
// worktree whose run is still executing in the store is always kept.
func pruneStalePRWorktrees(ctx context.Context, o PRDispatchOptions) {
	warn := func(format string, args ...any) {
		if o.Stderr != nil {
			fmt.Fprintf(o.Stderr, "worktree cleanup warning: "+format+"\n", args...)
		}
	}
	ws, err := workspace.New(o.Checkout, config.DataDir(o.Checkout))
	if err != nil {
		warn("%v", err)
		return
	}
	mgr, err := run.Open(o.Config, o.Checkout)
	if err != nil {
		warn("%v", err)
		return
	}
	defer mgr.Close()
	keep := func(runID string) bool {
		stored, err := mgr.Store.GetRun(ctx, runID)
		return err == nil && stored.State == run.StateExecuting
	}
	removed, freed, err := ws.StalePrune(time.Now().Add(-prWorktreeRetention), keep)
	if err != nil {
		warn("%v", err)
	}
	if len(removed) > 0 && o.Stderr != nil {
		fmt.Fprintf(o.Stderr, "worktree cleanup: removed %d stale worktrees, freed %d bytes\n", len(removed), freed)
	}
}
