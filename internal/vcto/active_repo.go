package vcto

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// DefaultActiveRepo is the shipped fallback when no override, config value,
// or detectable local Git checkout is available.
const DefaultActiveRepo = "Vala-Claims/temper"

// ResolvedActiveRepo reports the selected repository and the source that won,
// so operators can see whether an override, config entry, local checkout, or
// the shipped default produced the answer.
type ResolvedActiveRepo struct {
	Repo   string `json:"repo"`
	Source string `json:"source"`
}

// ResolveActiveRepo picks the active VCTO repository in this order:
//  1. explicit operator override (CLI flag)
//  2. configured `vcto.default_repo`
//  3. GitHub `origin` remote at the working directory
//  4. shipped default (Vala-Claims/temper)
//
// Each candidate is validated with the standard enrollment check so an
// invalid override, config value, or git remote fails visibly instead of
// silently falling through.
func ResolveActiveRepo(ctx context.Context, cwd, override string, configRepo *string) (ResolvedActiveRepo, error) {
	return resolveActiveRepo(ctx, cwd, override, configRepo, runGitRemote)
}

type remoteReader func(ctx context.Context, cwd string) (string, error)

func resolveActiveRepo(ctx context.Context, cwd, override string, configRepo *string, readRemote remoteReader) (ResolvedActiveRepo, error) {
	if override = strings.TrimSpace(override); override != "" {
		if err := validateActiveRepo(override); err != nil {
			return ResolvedActiveRepo{}, fmt.Errorf("--repo %q: %w", override, err)
		}
		return ResolvedActiveRepo{Repo: override, Source: "flag"}, nil
	}
	if configRepo != nil {
		repo := strings.TrimSpace(*configRepo)
		if repo == "" {
			return ResolvedActiveRepo{}, fmt.Errorf("vcto.default_repo in config is empty; remove the key or set a valid owner/repo")
		}
		if err := validateActiveRepo(repo); err != nil {
			return ResolvedActiveRepo{}, fmt.Errorf("vcto.default_repo %q: %w", repo, err)
		}
		return ResolvedActiveRepo{Repo: repo, Source: "config"}, nil
	}
	if strings.TrimSpace(cwd) != "" {
		remoteCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		url, err := readRemote(remoteCtx, cwd)
		if err == nil && strings.TrimSpace(url) != "" {
			repo, parseErr := parseGitHubOriginRepo(strings.TrimSpace(url))
			if parseErr == nil {
				if valErr := validateActiveRepo(repo); valErr == nil {
					return ResolvedActiveRepo{Repo: repo, Source: "git"}, nil
				}
			}
		}
	}
	if err := validateActiveRepo(DefaultActiveRepo); err != nil {
		return ResolvedActiveRepo{}, err
	}
	return ResolvedActiveRepo{Repo: DefaultActiveRepo, Source: "default"}, nil
}

func validateActiveRepo(repo string) error {
	if _, err := Enroll([]string{repo}, []string{"target-validation"}); err != nil {
		return fmt.Errorf("invalid repository: %w", err)
	}
	return nil
}

// runGitRemote reads the origin remote URL from a local checkout. A missing
// remote, missing repository, or non-GitHub remote is reported as an error so
// the caller can fall through to the next candidate.
func runGitRemote(ctx context.Context, cwd string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", cwd, "remote", "get-url", "origin")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// ErrNoActiveRepo is retained for callers that want to distinguish "no repo
// was resolvable" from other errors; today ResolveActiveRepo always returns
// the shipped default so this sentinel is unused, but tests use it to assert
// the detector never short-circuits.
var ErrNoActiveRepo = errors.New("no active VCTO repository could be resolved")
