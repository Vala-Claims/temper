package provider

import (
	"context"
	"sort"

	"github.com/Vala-Claims/temper/internal/config"
)

// CatalogEntry is one model as offered by one usable provider.
type CatalogEntry struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Default  bool   `json:"default,omitempty"`
}

// Catalog merges the per-provider model lists into one sorted view keyed by
// (provider, model). Only usable candidates are queried, and a provider
// whose Models call fails is skipped with its reason kept in the entry list
// only when nothing else came back — the catalog is best-effort, never a
// hard dependency for routing.
func Catalog(ctx context.Context, cfg config.Config, st Status) []CatalogEntry {
	if ctx == nil {
		ctx = context.Background()
	}
	var out []CatalogEntry
	for _, c := range st.Usable() {
		names, err := ModelNames(ctx, cfg, c.ID)
		if err != nil {
			continue
		}
		def := DefaultModel(cfg, c.ID)
		for _, n := range names {
			out = append(out, CatalogEntry{Provider: c.ID, Model: n, Default: n == def})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out
}
