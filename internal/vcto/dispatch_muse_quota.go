package vcto

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
)

// museQuotaMaxAge bounds how stale a Muse allowance may be before it blocks dispatch.
const museQuotaMaxAge = 15 * time.Minute

// ReadMuseDispatchQuota reads Muse's subscription allowance and converts it to a DispatchQuota.
func ReadMuseDispatchQuota(ctx context.Context) (DispatchQuota, error) {
	muse, err := agent.ResolveMuseBuild(ctx)
	if err != nil {
		return DispatchQuota{}, err
	}
	allowance, err := muse.Allowance(ctx)
	if err != nil {
		return DispatchQuota{}, fmt.Errorf("read Muse allowance: %w", err)
	}
	if allowance == nil {
		return DispatchQuota{museMissing: true}, nil
	}
	now := time.Now()
	diff := now.UnixMilli() - allowance.AsOfMs
	if diff < 0 {
		diff = -diff
	}
	if diff > int64(museQuotaMaxAge.Milliseconds()) {
		return DispatchQuota{museMissing: true}, nil
	}
	return DispatchQuota{muse: allowance}, nil
}

func (q DispatchQuota) museWindow(key string, allowance *agent.MuseAllowance, now time.Time) *QuotaWindow {
	var item agent.MuseAllowanceWindow
	switch key {
	case "window":
		item = allowance.Window
	case "weekly":
		item = allowance.Weekly
	default:
		return nil
	}
	if item.UsedPercent == nil || *item.UsedPercent < 0 || *item.UsedPercent > 100 || item.ResetsAtMs <= 0 {
		return nil
	}
	reset := time.UnixMilli(item.ResetsAtMs)
	if !reset.After(now) {
		return nil
	}
	remaining := int(math.Floor(100 - *item.UsedPercent))
	return &QuotaWindow{RemainingPercent: &remaining, ResetsAt: reset}
}
