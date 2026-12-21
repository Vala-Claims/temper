package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/event"
	"github.com/Vala-Claims/temper/internal/forge"
	"github.com/Vala-Claims/temper/internal/run"
	"github.com/Vala-Claims/temper/internal/workspace"
)

// Forge and task-lifecycle commands: pr create/status, archive/restore/delete,
// and workspace clean. All state-changing commands append to the run's event
// stream so the lifecycle stays observable via inspect.

func prCmd(cfgPath *string) *cobra.Command {
	cmd := &cobra.Command{Use: "pr", Short: "Pull-request lifecycle for a run"}
	var runID, title, body, base, head, remote string
	var draft bool
	create := &cobra.Command{
		Use:   "create",
		Short: "Publish the run branch and open a GitHub PR",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(runID) == "" || strings.TrimSpace(title) == "" {
				return fmt.Errorf("--run and --title are required")
			}
			return prCreate(cmd.Context(), *cfgPath, runID, title, body, base, head, remote, draft)
		},
	}
	create.Flags().StringVar(&runID, "run", "", "run id")
	create.Flags().StringVar(&title, "title", "", "PR title")
	create.Flags().StringVar(&body, "body", "", "PR body")
	create.Flags().StringVar(&base, "base", "", "PR base branch (default: configured or repo default)")
	create.Flags().StringVar(&head, "head", "", "PR head branch (default: run branch)")
	create.Flags().StringVar(&remote, "remote", "origin", "git remote to publish to")
	create.Flags().BoolVar(&draft, "draft", false, "open as draft")
	var statusRun, statusRef string
	status := &cobra.Command{
		Use:   "status",
		Short: "Detect and sync the run PR plus CI checks",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(statusRun) == "" {
				return fmt.Errorf("--run is required")
			}
			return prStatus(cmd.Context(), *cfgPath, statusRun, statusRef)
		},
	}
	status.Flags().StringVar(&statusRun, "run", "", "run id")
	status.Flags().StringVar(&statusRef, "ref", "", "PR number, branch, or commit (default: run branch)")
	var readyRun, readyCheckout string
	var readyNumber int
	ready := &cobra.Command{
		Use:   "ready",
		Short: "Mark a PR ready for review (preview shows the draft; --apply flips it)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			apply, _ := cmd.Flags().GetBool("apply")
			return prReady(cmd.Context(), *cfgPath, readyRun, readyCheckout, readyNumber, apply)
		},
	}
	ready.Flags().StringVar(&readyRun, "run", "", "run id to journal the event to (optional)")
	ready.Flags().StringVar(&readyCheckout, "checkout", "", "repo checkout to run gh in (default: run workspace or cwd)")
	ready.Flags().IntVar(&readyNumber, "pr", 0, "PR number (default: detect from branch)")
	ready.Flags().Bool("apply", false, "mark ready instead of reporting readiness")
	var closeRun, closeCheckout string
	var closeNumber int
	close := &cobra.Command{
		Use:   "close",
		Short: "Close a PR without merging (preview shows state; --apply closes)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			apply, _ := cmd.Flags().GetBool("apply")
			return prClose(cmd.Context(), *cfgPath, closeRun, closeCheckout, closeNumber, apply)
		},
	}
	close.Flags().StringVar(&closeRun, "run", "", "run id to journal the event to (optional)")
	close.Flags().StringVar(&closeCheckout, "checkout", "", "repo checkout to run gh in (default: run workspace or cwd)")
	close.Flags().IntVar(&closeNumber, "pr", 0, "PR number (default: detect from branch)")
	close.Flags().Bool("apply", false, "close instead of reporting state")
	var mergeRun, mergeCheckout, mergeHead, mergeMethod string
	var mergeNumber int
	merge := &cobra.Command{
		Use:   "merge",
		Short: "Merge a PR at an explicit expected head (--head pinned, --apply merges)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			apply, _ := cmd.Flags().GetBool("apply")
			return prMerge(cmd.Context(), *cfgPath, mergeRun, mergeCheckout, mergeNumber, mergeHead, mergeMethod, apply)
		},
	}
	merge.Flags().StringVar(&mergeRun, "run", "", "run id to journal the event to (optional)")
	merge.Flags().StringVar(&mergeCheckout, "checkout", "", "repo checkout to run gh in (default: run workspace or cwd)")
	merge.Flags().IntVar(&mergeNumber, "pr", 0, "PR number (default: detect from branch)")
	merge.Flags().StringVar(&mergeHead, "head", "", "expected full PR head SHA")
	merge.Flags().StringVar(&mergeMethod, "method", "merge", "merge, squash, or rebase")
	merge.Flags().Bool("apply", false, "merge instead of reporting readiness")
	var commentRun, commentCheckout, commentBody, reviewState string
	var commentNumber int
	comment := &cobra.Command{
		Use:   "comment",
		Short: "List, post, or review-state a PR",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return prComment(cmd.Context(), *cfgPath, commentRun, commentCheckout, commentNumber, commentBody, reviewState)
		},
	}
	comment.Flags().StringVar(&commentRun, "run", "", "run id to journal the event to (optional)")
	comment.Flags().StringVar(&commentCheckout, "checkout", "", "repo checkout to run gh in (default: run workspace or cwd)")
	comment.Flags().IntVar(&commentNumber, "pr", 0, "PR number (default: detect from branch)")
	comment.Flags().StringVar(&commentBody, "body", "", "comment or review body")
	comment.Flags().StringVar(&reviewState, "review", "", "also submit a review: approve, comment, or request-changes")
	cmd.AddCommand(create, status, ready, close, merge, comment)
	return cmd
}

func archiveCmd(cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "archive <run-id>",
		Short: "Archive a run (restorable)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return setArchived(cmd, *cfgPath, args[0], true)
		},
	}
}

func restoreCmd(cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "restore <run-id>",
		Short: "Restore an archived run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return setArchived(cmd, *cfgPath, args[0], false)
		},
	}
}

func deleteCmd(cfgPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <run-id>",
		Short: "Delete a run and its events (irreversible)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, _, mgr, err := openLifecycle(*cfgPath)
			if err != nil {
				return err
			}
			defer mgr.Close()
			if _, _, err := mgr.Load(cmd.Context(), args[0]); err != nil {
				return err
			}
			if err := mgr.Store.DeleteRun(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Fprintf(os.Stdout, "deleted %s\n", args[0])
			return nil
		},
	}
}

func workspaceCmd(cfgPath *string) *cobra.Command {
	cmd := &cobra.Command{Use: "workspace", Short: "Worktree inspection and cleanup"}
	var runID string
	var all, dry bool
	clean := &cobra.Command{
		Use:   "clean",
		Short: "Remove worktrees and report disk usage",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return workspaceClean(cmd, *cfgPath, runID, all, dry)
		},
	}
	clean.Flags().StringVar(&runID, "run", "", "remove one run's worktree")
	clean.Flags().BoolVar(&all, "all", false, "prune all orphaned worktree dirs")
	clean.Flags().BoolVar(&dry, "dry-run", false, "report only, delete nothing")
	cmd.AddCommand(clean)
	return cmd
}

func openLifecycle(cfgPath string) (*config.Loaded, string, *run.Manager, error) {
	loaded, err := config.Load(config.Flags{Config: cfgPath})
	if err != nil {
		return nil, "", nil, err
	}
	root, err := loaded.Config.WorkspaceRoot()
	if err != nil {
		return nil, "", nil, err
	}
	mgr, err := run.Open(loaded.Config, root)
	if err != nil {
		return nil, "", nil, err
	}
	return loaded, root, mgr, nil
}

func prCreate(ctx context.Context, cfgPath, runID, title, body, base, head, remote string, draft bool) error {
	loaded, root, mgr, err := openLifecycle(cfgPath)
	if err != nil {
		return err
	}
	defer mgr.Close()
	r, _, err := mgr.Load(ctx, runID)
	if err != nil {
		return err
	}
	dir := strings.TrimSpace(r.Workspace)
	if dir == "" {
		dir = root
	}
	ws := &workspace.Manager{RepoRoot: root, DataDir: config.DataDir(root), Worktree: dir}
	branch := strings.TrimSpace(head)
	if branch == "" {
		branch, err = ws.CurrentBranch()
		if strings.TrimSpace(branch) == "" {
			if err != nil {
				return fmt.Errorf("resolve run branch: %w (pass --head)", err)
			}
			return fmt.Errorf("resolve run branch: detached HEAD (pass --head)")
		}
	}
	gh := forge.NewGitHub()
	pr, found, ferr := gh.Find(ctx, dir, branch)
	if ferr != nil {
		return ferr
	}
	if found {
		_ = mgr.RecordEvent(ctx, runID, event.PRSynced, "operator", prEventData(pr))
		fmt.Fprintf(os.Stdout, "exists #%d %s\n", pr.Number, pr.URL)
		return nil
	}
	if err := ws.Publish(remote); err != nil {
		return err
	}
	_ = mgr.RecordEvent(ctx, runID, event.BranchPublished, "operator", map[string]any{
		"branch": branch, "remote": remote,
	})
	if strings.TrimSpace(base) == "" {
		base = workspace.ResolveBase(root, loaded.Config.Workspace.BaseBranch)
		base = strings.TrimPrefix(base, "origin/")
		if base == "HEAD" {
			base = ""
		}
	}
	pr, err = gh.Create(ctx, dir, forge.CreateOptions{
		Title: title, Body: body, Base: base, Head: branch, Draft: draft,
	})
	if err != nil {
		return err
	}
	_ = mgr.RecordEvent(ctx, runID, event.PRCreated, "operator", prEventData(pr))
	fmt.Fprintf(os.Stdout, "created #%d %s\n", pr.Number, pr.URL)
	return nil
}

func prStatus(ctx context.Context, cfgPath, runID, ref string) error {
	_, root, mgr, err := openLifecycle(cfgPath)
	if err != nil {
		return err
	}
	defer mgr.Close()
	r, _, err := mgr.Load(ctx, runID)
	if err != nil {
		return err
	}
	dir := strings.TrimSpace(r.Workspace)
	if dir == "" {
		dir = root
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ws := &workspace.Manager{RepoRoot: root, DataDir: config.DataDir(root), Worktree: dir}
		ref, err = ws.CurrentBranch()
		if strings.TrimSpace(ref) == "" {
			if err != nil {
				return fmt.Errorf("resolve run branch: %w (pass --ref)", err)
			}
			return fmt.Errorf("resolve run branch: detached HEAD (pass --ref)")
		}
	}
	gh := forge.NewGitHub()
	pr, found, err := gh.Find(ctx, dir, ref)
	if err != nil {
		return err
	}
	if !found {
		checks, cerr := gh.Checks(ctx, dir, ref)
		if cerr != nil {
			fmt.Fprintf(os.Stdout, "no open PR for %s\n", ref)
			return nil
		}
		printChecks(checks)
		return nil
	}
	pr, err = gh.Sync(ctx, dir, pr.Number)
	if err != nil {
		return err
	}
	_ = mgr.RecordEvent(ctx, runID, event.PRSynced, "operator", prEventData(pr))
	_ = mgr.RecordEvent(ctx, runID, event.ChecksReported, "operator", map[string]any{
		"number": pr.Number, "verdict": pr.Verdict(), "checks": pr.Checks,
	})
	fmt.Fprintf(os.Stdout, "#%d %s [%s] %s\n", pr.Number, pr.Title, pr.Verdict(), pr.URL)
	printChecks(pr.Checks)
	return nil
}

// prCtx resolves the checkout dir, PR number, and optional journal manager:
// --checkout wins, else the run workspace, else cwd. A missing run means the
// command speaks gh in the directory without journaling.
type prCtx struct {
	dir    string
	number int
	mgr    *run.Manager
	runID  string
	close  func()
}

func resolvePR(ctx context.Context, cfgPath, runID, checkout string, number int) (*prCtx, error) {
	gh := forge.NewGitHub()
	dir := strings.TrimSpace(checkout)
	c := &prCtx{close: func() {}}
	if strings.TrimSpace(runID) != "" {
		_, root, mgr, err := openLifecycle(cfgPath)
		if err != nil {
			return nil, err
		}
		c.mgr = mgr
		c.runID = runID
		c.close = func() { mgr.Close() }
		if dir == "" {
			r, _, err := mgr.Load(ctx, runID)
			if err != nil {
				mgr.Close()
				return nil, err
			}
			dir = strings.TrimSpace(r.Workspace)
			if dir == "" {
				dir = root
			}
		}
	}
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			c.close()
			return nil, err
		}
		dir = wd
	}
	c.dir = dir
	if number <= 0 {
		ws := &workspace.Manager{RepoRoot: dir, DataDir: config.DataDir(dir), Worktree: dir}
		branch, err := ws.CurrentBranch()
		if strings.TrimSpace(branch) == "" {
			c.close()
			if err != nil {
				return nil, fmt.Errorf("resolve branch: %w (pass --pr)", err)
			}
			return nil, fmt.Errorf("resolve branch: detached HEAD (pass --pr)")
		}
		pr, found, err := gh.Find(ctx, dir, branch)
		if err != nil {
			c.close()
			return nil, err
		}
		if !found {
			c.close()
			return nil, fmt.Errorf("no open PR for %s", branch)
		}
		number = pr.Number
	}
	c.number = number
	return c, nil
}

func (c *prCtx) journal(ctx context.Context, typ string, data map[string]any) {
	if c.mgr != nil {
		_ = c.mgr.RecordEvent(ctx, c.runID, typ, "operator", data)
	}
}

func prReady(ctx context.Context, cfgPath, runID, checkout string, number int, apply bool) error {
	pc, err := resolvePR(ctx, cfgPath, runID, checkout, number)
	if err != nil {
		return err
	}
	defer pc.close()
	gh := forge.NewGitHub()
	if !apply {
		pr, err := gh.Sync(ctx, pc.dir, pc.number)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "#%d %s [%s] %s\n", pr.Number, pr.Title, pr.State, pr.URL)
		return nil
	}
	pr, err := gh.Ready(ctx, pc.dir, pc.number)
	if err != nil {
		return err
	}
	pc.journal(ctx, event.PRReady, prEventData(pr))
	fmt.Fprintf(os.Stdout, "ready #%d %s\n", pr.Number, pr.URL)
	return nil
}

func prClose(ctx context.Context, cfgPath, runID, checkout string, number int, apply bool) error {
	pc, err := resolvePR(ctx, cfgPath, runID, checkout, number)
	if err != nil {
		return err
	}
	defer pc.close()
	gh := forge.NewGitHub()
	if !apply {
		pr, err := gh.Sync(ctx, pc.dir, pc.number)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "#%d %s [%s] %s\n", pr.Number, pr.Title, pr.State, pr.URL)
		return nil
	}
	pr, err := gh.Close(ctx, pc.dir, pc.number)
	if err != nil {
		return err
	}
	pc.journal(ctx, event.PRClosed, prEventData(pr))
	fmt.Fprintf(os.Stdout, "closed #%d %s\n", pr.Number, pr.URL)
	return nil
}

func prMerge(ctx context.Context, cfgPath, runID, checkout string, number int, head, method string, apply bool) error {
	pc, err := resolvePR(ctx, cfgPath, runID, checkout, number)
	if err != nil {
		return err
	}
	defer pc.close()
	gh := forge.NewGitHub()
	head = strings.TrimSpace(head)
	if !apply {
		pr, err := gh.Sync(ctx, pc.dir, pc.number)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "#%d %s [%s] %s\n", pr.Number, pr.Title, pr.Verdict(), pr.URL)
		printChecks(pr.Checks)
		if head != "" {
			fmt.Fprintf(os.Stdout, "head %s (use --apply to merge)\n", head)
		}
		return nil
	}
	if head == "" {
		return fmt.Errorf("--head with the expected full PR head SHA is required to merge")
	}
	pr, err := gh.Merge(ctx, pc.dir, pc.number, head, method)
	if err != nil {
		return err
	}
	pc.journal(ctx, event.PRMerged, prEventData(pr))
	fmt.Fprintf(os.Stdout, "merged #%d %s\n", pr.Number, pr.URL)
	return nil
}

func prComment(ctx context.Context, cfgPath, runID, checkout string, number int, body, review string) error {
	pc, err := resolvePR(ctx, cfgPath, runID, checkout, number)
	if err != nil {
		return err
	}
	defer pc.close()
	gh := forge.NewGitHub()
	body = strings.TrimSpace(body)
	review = strings.ToLower(strings.TrimSpace(review))
	if body == "" && review == "" {
		cs, err := gh.Comments(ctx, pc.dir, pc.number)
		if err != nil {
			return err
		}
		printComments(cs)
		pc.journal(ctx, event.PRSynced, map[string]any{"number": pc.number, "comments": len(cs)})
		return nil
	}
	if review != "" {
		if err := gh.Review(ctx, pc.dir, pc.number, review, body); err != nil {
			return err
		}
	} else if err := gh.Comment(ctx, pc.dir, pc.number, body); err != nil {
		return err
	}
	pc.journal(ctx, event.ReviewCommented, map[string]any{
		"number": pc.number, "review": review, "body": body,
	})
	fmt.Fprintf(os.Stdout, "commented #%d\n", pc.number)
	return nil
}

func printComments(cs []forge.Comment) {
	if len(cs) == 0 {
		fmt.Fprintln(os.Stdout, "no comments")
		return
	}
	for _, c := range cs {
		anchor := ""
		if c.Path != "" {
			anchor = fmt.Sprintf("  %s:%d", c.Path, c.Line)
		}
		fmt.Fprintf(os.Stdout, "%s%s\n  %s\n", c.Author, anchor, strings.SplitN(c.Body, "\n", 2)[0])
	}
}
func prEventData(pr forge.PR) map[string]any {
	return map[string]any{
		"number": pr.Number, "url": pr.URL, "title": pr.Title,
		"state": pr.State, "head": pr.Head, "base": pr.Base,
		"draft": pr.Draft, "verdict": pr.Verdict(),
	}
}

func printChecks(checks []forge.Check) {
	if len(checks) == 0 {
		fmt.Fprintln(os.Stdout, "no checks reported")
		return
	}
	for _, c := range checks {
		fmt.Fprintf(os.Stdout, "  %-8s %s\n", c.State, c.Name)
	}
}

func setArchived(cmd *cobra.Command, cfgPath, runID string, archived bool) error {
	_, _, mgr, err := openLifecycle(cfgPath)
	if err != nil {
		return err
	}
	defer mgr.Close()
	if _, _, err := mgr.Load(cmd.Context(), runID); err != nil {
		return err
	}
	if err := mgr.Store.SetArchived(cmd.Context(), runID, archived); err != nil {
		return err
	}
	typ := event.TaskArchived
	verb := "archived"
	if !archived {
		typ = event.TaskRestored
		verb = "restored"
	}
	_ = mgr.RecordEvent(cmd.Context(), runID, typ, "operator", map[string]any{"run": runID})
	fmt.Fprintf(os.Stdout, "%s %s\n", verb, runID)
	return nil
}

func workspaceClean(cmd *cobra.Command, cfgPath, runID string, all, dry bool) error {
	_, root, mgr, err := openLifecycle(cfgPath)
	if err != nil {
		return err
	}
	defer mgr.Close()
	ws, err := workspace.New(root, config.DataDir(root))
	if err != nil {
		return err
	}
	usage, _ := ws.DiskUsage()
	if strings.TrimSpace(runID) != "" && all {
		return fmt.Errorf("pass --run or --all, not both")
	}
	if strings.TrimSpace(runID) != "" {
		if _, _, err := mgr.Load(cmd.Context(), runID); err != nil {
			return err
		}
		before, _ := ws.DiskUsage()
		if dry {
			fmt.Fprintf(os.Stdout, "would remove worktree for %s (worktrees: %s)\n", runID, humanBytes(before))
			return nil
		}
		if err := ws.RemoveWorktree(runID); err != nil {
			return err
		}
		after, _ := ws.DiskUsage()
		_ = mgr.RecordEvent(cmd.Context(), runID, event.WorktreeClean, "operator", map[string]any{
			"run": runID, "freed": before - after,
		})
		fmt.Fprintf(os.Stdout, "removed worktree for %s (freed %s, worktrees: %s)\n", runID, humanBytes(before-after), humanBytes(after))
		return nil
	}
	orphans, orphanBytes, err := ws.Orphans()
	if err != nil {
		return err
	}
	if !all || dry {
		fmt.Fprintf(os.Stdout, "worktrees: %s in %d orphaned dirs (%s reclaimable)\n", humanBytes(usage), len(orphans), humanBytes(orphanBytes))
		for _, o := range orphans {
			fmt.Fprintf(os.Stdout, "  %s (%s)\n", o.Path, humanBytes(o.Bytes))
		}
		if !all {
			fmt.Fprintln(os.Stdout, "pass --all to prune orphans, --run <id> to remove one worktree")
		}
		return nil
	}
	removed, freed, err := ws.Prune()
	if err != nil {
		return err
	}
	after, _ := ws.DiskUsage()
	fmt.Fprintf(os.Stdout, "pruned %d dirs (freed %s, worktrees: %s)\n", len(removed), humanBytes(freed), humanBytes(after))
	return nil
}

func humanBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%cB", float64(n)/float64(div), "KMGT"[exp])
}
