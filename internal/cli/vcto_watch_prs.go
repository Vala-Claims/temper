package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func vctoWatchPRsCmd(poll func(context.Context, string, string, io.Writer) error) *cobra.Command {
	var repo, path string
	var interval time.Duration
	var once bool
	cmd := &cobra.Command{
		Use: "watch-prs", Short: "Report GitHub PR changes as JSON lines (read-only, no Linear sweep)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if interval < time.Minute {
				return fmt.Errorf("--interval must be at least 1m")
			}
			resolved, err := resolveSingleVCTORepo(cmd, repo)
			if err != nil {
				return err
			}
			if path == "" {
				path = filepath.Join(".temper", "pr-watch", strings.ToLower(resolved.Repo)+".json")
			}
			return watchPRLoop(cmd.Context(), interval, once, cmd.ErrOrStderr(), func(ctx context.Context) error {
				return poll(ctx, resolved.Repo, path, cmd.OutOrStdout())
			})
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "GitHub owner/repository (defaults to the active repository)")
	cmd.Flags().StringVar(&path, "state", "", "private single-writer checkpoint (default .temper/pr-watch/owner/repo.json)")
	cmd.Flags().DurationVar(&interval, "interval", 2*time.Minute, "delay between polls (minimum 1m)")
	cmd.Flags().BoolVar(&once, "once", false, "poll once, update the checkpoint and exit")
	return cmd
}

// Wait after each attempt rather than queueing ticks behind a slow GitHub read.
func watchPRLoop(ctx context.Context, interval time.Duration, once bool, log io.Writer, poll func(context.Context) error) error {
	delay := interval
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := poll(attempt)
		cancel()
		if once {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			if delay < 15*time.Minute {
				delay = min(2*delay, 15*time.Minute)
			}
			fmt.Fprintf(log, "PR watch failed: %v; retrying in %s\n", err, delay)
		} else {
			delay = interval
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
	return nil
}
