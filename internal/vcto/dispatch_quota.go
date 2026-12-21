package vcto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
)

const (
	hermesQuotaMaxAge         = 15 * time.Minute
	hermesQuotaRefreshMaxAge  = 600
	hermesQuotaRefreshTimeout = 45 * time.Second
)

type hermesQuotaSnapshot struct {
	FetchedAt time.Time                      `json:"fetched_at"`
	Providers map[string]hermesQuotaProvider `json:"providers"`
}

type hermesQuotaProvider struct {
	Unavailable string   `json:"unavailable_reason"`
	Details     []string `json:"details"`
	Windows     []struct {
		Used  *float64  `json:"used_percent"`
		Reset time.Time `json:"reset_at"`
	} `json:"windows"`
}

// ReadHermesDispatchQuota reads only Hermes' cached quota status. It does not refresh providers.
func ReadHermesDispatchQuota(ctx context.Context, profile string) (DispatchQuota, error) {
	args := []string{"quota", "status", "--cached", "--json"}
	if profile != "" {
		if !teamPattern.MatchString(profile) {
			return DispatchQuota{}, fmt.Errorf("invalid Hermes profile name")
		}
		args = append([]string{"--profile", profile}, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "hermes", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return DispatchQuota{}, err
	}
	if err = cmd.Start(); err != nil {
		return DispatchQuota{}, fmt.Errorf("start Hermes quota CLI: %w", err)
	}
	const max = 1 << 20
	data, readErr := io.ReadAll(io.LimitReader(stdout, max+1))
	if len(data) > max || readErr != nil {
		cancel()
		_ = cmd.Wait()
		return DispatchQuota{}, fmt.Errorf("could not read a bounded Hermes quota response")
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return DispatchQuota{}, fmt.Errorf("Hermes quota status failed: %w", err)
	}
	var snapshot hermesQuotaSnapshot
	if json.Unmarshal(data, &snapshot) != nil || snapshot.Providers == nil {
		return DispatchQuota{}, errors.New("invalid Hermes quota JSON")
	}
	return DispatchQuota{snapshot: snapshot}, nil
}

// RefreshHermesQuota asks the Hermes quota plugin to refresh its cache when it
// is older than the bounded max age. Output is discarded and failures are
// non-fatal to the caller; no account data or provider output is logged.
func RefreshHermesQuota(ctx context.Context, profile string) error {
	args := []string{"quota", "status", "--json", "--max-age", fmt.Sprintf("%d", hermesQuotaRefreshMaxAge)}
	if profile != "" {
		if !teamPattern.MatchString(profile) {
			return fmt.Errorf("invalid Hermes profile name")
		}
		args = append([]string{"--profile", profile}, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, hermesQuotaRefreshTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "hermes", args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("Hermes quota refresh timed out")
		}
		if ctx.Err() == context.Canceled || errors.Is(err, context.Canceled) {
			return fmt.Errorf("Hermes quota refresh canceled")
		}
		return fmt.Errorf("Hermes quota refresh failed: %w", err)
	}
	return nil
}

// DispatchQuota contains the subset of cached quota metadata used for routing.
type DispatchQuota struct {
	snapshot    hermesQuotaSnapshot
	muse        *agent.MuseAllowance
	museMissing bool
}

func (q DispatchQuota) apply(worker *WorkerStatus, now time.Time) {
	// OpenCode and OMP expose no usage meter Temper can read. Health,
	// capacity, and enrollment still apply; this window only keeps the
	// quota gate from inventing a Hermes account for them.
	if worker.HermesQuotaKey == "opencode" || worker.HermesQuotaKey == "omp" {
		remaining := 100
		worker.Quotas = []QuotaWindow{{RemainingPercent: &remaining, ResetsAt: now.Add(time.Hour)}}
		worker.quotaReason = ""
		return
	}
	// Muse workers use the subscription allowance, not the Hermes cache.
	if worker.HermesQuotaKey == "muse" {
		if q.museMissing {
			worker.Quotas = nil
			worker.quotaReason = "Muse subscription allowance is missing or stale"
			return
		}
		if q.muse == nil {
			worker.quotaReason = "muse subscription allowance is unavailable"
			return
		}
		worker.Quotas = nil
		for _, key := range []string{"window", "weekly"} {
			w := q.museWindow(key, q.muse, now)
			if w == nil {
				worker.quotaReason = "muse subscription allowance is incomplete"
				return
			}
			worker.Quotas = append(worker.Quotas, *w)
		}
		return
	}
	// Fall through to the Hermes quota path for non-Muse workers.
	// Using Hermes is exclusive: fixture values can never mask missing live data.
	worker.Quotas = nil
	provider, ok := q.snapshot.Providers[worker.HermesQuotaKey]
	switch {
	case worker.HermesQuotaKey == "":
		worker.quotaReason = "no Hermes quota entry configured"
		return
	case q.snapshot.FetchedAt.IsZero() || q.snapshot.FetchedAt.After(now) || now.Sub(q.snapshot.FetchedAt) >= hermesQuotaMaxAge:
		worker.quotaReason = "Hermes quota cache is missing or stale"
		return
	case !ok || provider.Unavailable != "" || len(provider.Windows) == 0:
		worker.quotaReason = "Hermes quota is unavailable or unmetered"
		return
	}
	for _, detail := range provider.Details {
		if strings.Contains(strings.ToLower(detail), "stale") {
			worker.quotaReason = "Hermes provider reading is stale"
			return
		}
	}
	for _, w := range provider.Windows {
		if w.Used == nil || *w.Used < 0 || *w.Used > 100 || !w.Reset.After(now) {
			worker.Quotas = nil
			worker.quotaReason = "Hermes quota window is unknown or needs refresh"
			return
		}
		remaining := int(math.Floor(100 - *w.Used))
		worker.Quotas = append(worker.Quotas, QuotaWindow{RemainingPercent: &remaining, ResetsAt: w.Reset})
	}
}
