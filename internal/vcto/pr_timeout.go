package vcto

import (
	"context"
	"fmt"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
)

// finalizeFailedPRRun turns a foreground PR run that could not verify its
// completion after an isolated failure or context expiry into a terminal run so the durable
// dispatch claim can be released. It never touches a run that is already
// terminal and never guesses a successful outcome.
func finalizeFailedPRRun(ctx context.Context, cfg config.Config, root, runID string, canceled bool) (string, error) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	mgr, err := run.Open(cfg, root)
	if err != nil {
		return "", fmt.Errorf("open run store for timeout cleanup: %w", err)
	}
	defer mgr.Close()
	stored, err := mgr.Store.GetRun(cleanupCtx, runID)
	if err != nil {
		return "", fmt.Errorf("read run for timeout cleanup: %w", err)
	}
	switch stored.State {
	case run.StateCompleted, run.StateFailed, run.StateCancelled:
		return stored.State, nil
	}
	state := run.StateFailed
	if canceled {
		state = run.StateCancelled
	}
	stored.State = state
	if err := mgr.Store.UpdateRun(cleanupCtx, stored); err != nil {
		return "", fmt.Errorf("mark failed or timed-out run %s: %w", state, err)
	}
	verified, err := mgr.Store.GetRun(cleanupCtx, runID)
	if err != nil || verified.State != state {
		return "", fmt.Errorf("could not verify terminal state for run %s", runID)
	}
	return state, nil
}

// releaseFailedPRClaim finalizes a failed or timed-out PR run and releases its exact
// dispatch reservation only after cancellation or a known isolated failure.
func releaseFailedPRClaim(ctx context.Context, cfg config.Config, root string, ledger *Ledger, req DispatchRequest, job PRJob, worker, runID string) (string, error) {
	canceled := ctx.Err() == context.Canceled
	state, err := finalizeFailedPRRun(ctx, cfg, root, runID, canceled)
	if err != nil {
		return "", err
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	ok, err := ledger.FinishDispatch(finishCtx, req, job.ID, worker, state+":"+runID)
	if err != nil {
		return "", fmt.Errorf("release dispatch claim: %w", err)
	}
	if !ok {
		return "", fmt.Errorf("release dispatch claim: no matching held claim")
	}
	return state, nil
}
