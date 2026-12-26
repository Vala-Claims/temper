package vcto

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Vala-Claims/temper/internal/prsandbox"
)

// A PR execution is distinct from manual dispatch even when its role is build.
type prExecution struct {
	job            prsandbox.Job
	origin         string
	prepare        func(string) error
	probe          prProbe
	identity       *reviewIdentity
	reportRejected bool
	dispatchAction string
}

type prWorker func(context.Context, string, string, prsandbox.Job) error
type prProbe func(context.Context, string, string) (prWorker, error)

var errIsolationRefused = errors.New("PR isolation refused")
var errIsolatedWorker = errors.New("isolated PR job failed")

func probePRWorker(ctx context.Context, origin, model string) (prWorker, error) {
	r, err := prsandbox.Probe(ctx, origin, model)
	if err != nil {
		return nil, err
	}
	return r.Run, nil
}

func (p *prExecution) resolve(ctx context.Context, worker WorkerStatus, model string) (func(context.Context, string, string, string) error, error) {
	if worker.Agent != "omp" || worker.Provider != "spark" {
		return nil, fmt.Errorf("%w: only OMP/Spark is supported", errIsolationRefused)
	}
	probe := p.probe
	if probe == nil {
		probe = probePRWorker
	}
	run, err := probe(ctx, p.origin, model)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errIsolationRefused, err)
	}
	return func(ctx context.Context, workspace, _, goal string) error {
		// Check even inactive route filenames: tracked inputs or reports must
		// never masquerade as controller evidence or redirect a host write.
		for _, name := range []string{prCommentsFileName, prChecksFileName, prFindingsFileName, prRemediationReport, "temper-pr-report.json", "temper-pr.diff", ".temper-output"} {
			if _, err := os.Lstat(filepath.Join(workspace, name)); !errors.Is(err, os.ErrNotExist) {
				return errIsolatedWorker
			}
		}
		if p.prepare != nil && p.prepare(workspace) != nil {
			return errIsolatedWorker
		}
		if p.job.Action == "remediate" {
			defer os.Remove(filepath.Join(workspace, prCommentsFileName))
		}
		if err := run(ctx, workspace, goal, p.job); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, context.DeadlineExceeded) {
				// The host-side run deadline fired and the sandboxed process
				// was reaped: propagate distinctly so the caller records a
				// timeout (and releases capacity) instead of a generic
				// isolated failure.
				return err
			}
			// Intake runs only after the process has finished. Reject unsafe
			// review output without rewriting a successful process outcome.
			if p.identity != nil && errors.Is(err, prsandbox.ErrReportRejected) {
				p.reportRejected = true
				return nil
			}
			return errIsolatedWorker
		}
		return nil
	}, nil
}
