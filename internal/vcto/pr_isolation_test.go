package vcto

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Vala-Claims/temper/internal/prsandbox"
)

func fixturePRProbe(context.Context, string, string) (prWorker, error) {
	return func(_ context.Context, workspace, _ string, job prsandbox.Job) error {
		if job.Action == "remediate" {
			if b, err := os.ReadFile(filepath.Join(workspace, prCommentsFileName)); err != nil || len(b) == 0 {
				return errors.New("missing review evidence")
			}
			if err := os.WriteFile(filepath.Join(workspace, "target.txt"), []byte("fixed\n"), 0600); err != nil {
				return err
			}
		}
		return os.WriteFile(filepath.Join(workspace, prRemediationReport), []byte("report\n"), 0600)
	}, nil
}

func TestPRIsolationGate(t *testing.T) {
	for _, action := range []string{"review", "incremental", "investigate", "classify", "remediate"} {
		pr := prExecution{job: prsandbox.Job{Action: action}, probe: fixturePRProbe}
		for _, w := range []WorkerStatus{{Agent: "codex", Provider: "openai"}, {Agent: "native", Provider: "ollama-cloud"}, {Agent: "omp", Provider: "omp"}, {Agent: "cursor", Provider: "cursor"}} {
			if _, err := pr.resolve(t.Context(), w, "spark/fixture"); !errors.Is(err, errIsolationRefused) {
				t.Fatalf("%s allowed %s", action, w.Agent)
			}
		}
		run, err := pr.resolve(t.Context(), WorkerStatus{Agent: "omp", Provider: "spark"}, "spark/fixture")
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, prCommentsFileName), []byte("tracked"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), dir, "spark/fixture", "test"); !errors.Is(err, errIsolatedWorker) {
			t.Fatal("accepted reserved evidence")
		}
	}
}

func TestPRIsolationDeadlinePropagates(t *testing.T) {
	probe := func(context.Context, string, string) (prWorker, error) {
		return func(context.Context, string, string, prsandbox.Job) error {
			return context.DeadlineExceeded
		}, nil
	}
	pr := prExecution{job: prsandbox.Job{Action: "remediate"}, probe: probe}
	run, err := pr.resolve(t.Context(), WorkerStatus{Agent: "omp", Provider: "spark"}, "spark/fixture")
	if err != nil {
		t.Fatal(err)
	}
	err = run(t.Context(), t.TempDir(), "spark/fixture", "test")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: got %v, want context.DeadlineExceeded", err)
	}
	if errors.Is(err, errIsolatedWorker) {
		t.Fatal("deadline must not collapse into errIsolatedWorker")
	}
}
