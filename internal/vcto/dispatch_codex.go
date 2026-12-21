package vcto

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/store"
	"github.com/Vala-Claims/temper/internal/workspace"
)

func executeForegroundBuild(ctx context.Context, cfg config.Config, root, base, model, goal string, route WorkerStatus, execute func(context.Context, string, string, string) error, identity *reviewIdentity, action string) (store.Run, error) {
	id := uuid.NewString()
	if identity != nil {
		switch action {
		case "classify":
			goal += identity.classifyInstructions(id)
		case "investigate":
			goal += identity.investigateInstructions(id)
		case "recheck":
			goal += identity.recheckInstructions(id)
		default:
			goal += identity.instructions(id)
		}
	}
	ws, err := workspace.New(root, config.DataDir(root))
	if err != nil {
		return store.Run{}, err
	}
	branch := "temper/" + id
	if err := ws.PrepareBranch(id, branch, base); err != nil {
		return store.Run{}, err
	}
	actualBranch, err := ws.CurrentBranch()
	if err != nil || ws.Root() == ws.RepoRoot || actualBranch != branch {
		return store.Run{}, fmt.Errorf("%s dispatch requires an isolated worktree on the expected branch", route.Agent)
	}
	mgr, err := run.Open(cfg, root)
	if err != nil {
		return store.Run{}, err
	}
	defer mgr.Close()
	r := store.Run{ID: id, Goal: goal, State: run.StateExecuting, Agent: route.Agent, Provider: route.Provider, Model: model, Workspace: ws.Root(), CreatedAt: time.Now().UTC()}
	if err := mgr.Store.CreateRun(ctx, r); err != nil {
		return store.Run{}, err
	}
	if err := execute(ctx, ws.Root(), model, goal); err != nil {
		return r, err // Keep capacity reserved when completion could not be verified.
	}
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	r.State = run.StateCompleted
	if err := mgr.Store.UpdateRun(check, r); err != nil {
		return store.Run{ID: id}, err
	}
	verified, err := mgr.Store.GetRun(check, id)
	if err != nil {
		return store.Run{ID: id}, err
	}
	return verified, nil
}
