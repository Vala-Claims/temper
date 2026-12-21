package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

// resolveSingleVCTORepo picks the active VCTO repository using the shared
// precedence (flag > config > local git remote > shipped default). The
// resolved repo and its source are returned so commands can surface the
// decision in their output.
func resolveSingleVCTORepo(cmd *cobra.Command, override string) (vcto.ResolvedActiveRepo, error) {
	path := ""
	if cmd.Flags().Lookup("config") != nil {
		var err error
		path, err = cmd.Flags().GetString("config")
		if err != nil {
			return vcto.ResolvedActiveRepo{}, err
		}
	}
	cfg, err := config.Load(config.Flags{Config: path})
	if err != nil {
		return vcto.ResolvedActiveRepo{}, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Second)
	defer cancel()
	return vcto.ResolveActiveRepo(ctx, cwd, override, cfg.Config.VCTO.DefaultRepo)
}

// resolveVCTORepos retains the multi-repo API used by sync-style commands.
// An explicit --repo override still participates in the shared precedence.
func resolveVCTORepos(cmd *cobra.Command, repos []string) ([]string, error) {
	out, _, err := resolveVCTOReposWithSource(cmd, repos)
	return out, err
}

// resolveVCTOReposWithSource returns the resolved repository list and the
// source label that produced the first entry. Callers that need to surface
// provenance (such as `sync`) use this form; callers that only need the
// list keep using resolveVCTORepos.
func resolveVCTOReposWithSource(cmd *cobra.Command, repos []string) ([]string, string, error) {
	if cmd.Flags().Changed("repo") {
		out, err := validateVCTORepos(repos)
		return out, "flag", err
	}
	resolved, err := resolveSingleVCTORepo(cmd, "")
	if err != nil {
		return nil, "", err
	}
	out, err := validateVCTORepos([]string{resolved.Repo})
	return out, resolved.Source, err
}

// vctoTUIOptions resolves the VCTO pane inputs (ledger path, repos, teams)
// from the loaded config so the TUI reads the same scope the CLI writes.
func vctoTUIOptions(loaded *config.Loaded) (ledger string, repos, teams []string) {
	ledger = vcto.DefaultLedgerPath
	teams = loaded.Config.VCTO.LinearTeams
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if r, err := vcto.ResolveActiveRepo(ctx, cwd, "", loaded.Config.VCTO.DefaultRepo); err == nil {
		repos = []string{r.Repo}
	}
	return ledger, repos, teams
}

func validateVCTORepos(repos []string) ([]string, error) {
	if _, err := vcto.Enroll(repos, []string{"target-validation"}); err != nil {
		return nil, fmt.Errorf("resolve VCTO repository: %w", err)
	}
	out := make([]string, 0, len(repos))
	seen := make(map[string]bool, len(repos))
	for _, repo := range repos {
		key := strings.ToLower(repo)
		if !seen[key] {
			out = append(out, repo)
			seen[key] = true
		}
	}
	return out, nil
}

func vctoTargetCmd() *cobra.Command {
	var repos []string
	cmd := &cobra.Command{Use: "target", Short: "Show the active VCTO repository without contacting GitHub", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		override := ""
		if len(repos) > 0 {
			override = repos[0]
		}
		resolved, err := resolveSingleVCTORepo(cmd, override)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
			Repo   string `json:"active_repo"`
			Source string `json:"source"`
			Mode   string `json:"mode"`
		}{Repo: resolved.Repo, Source: resolved.Source, Mode: "observe-only"})
	}}
	cmd.Flags().StringSliceVar(&repos, "repo", nil, "override the active repository")
	return cmd
}
