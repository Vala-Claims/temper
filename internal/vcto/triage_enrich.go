package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Vala-Claims/temper/internal/provider"
)

// Bounds on generated criteria: a chatty model cannot smuggle unbounded
// content into a ticket description, and unusable answers are errors, not
// silently trimmed guesses.
const (
	criteriaMax         = 5
	criteriaMin         = 2
	criteriaMaxRunes    = 300
	enrichDefaultTokens = 400
)

// criterionGenerator drafts missing acceptance criteria for one issue. The
// sweep consults it only when criteria are absent; any failure renders the
// candidate blocked rather than written.
type criterionGenerator interface {
	Criteria(ctx context.Context, title, description, repo string) ([]string, error)
}

// Enricher drafts acceptance criteria by consulting an OpenAI-compatible
// generation endpoint. apiKey may be empty for keyless endpoints (the
// tailnet-internal spark server); authenticated endpoints pass the
// bearer key resolved from the environment by the caller. The model
// must answer with a JSON array of strings; a fenced or prose-wrapped
// answer is extracted, never invented.
type Enricher struct {
	url, model string
	maxTokens  int
	apiKey     string
}

// NewEnricher validates and constructs the enrichment client. url is the
// OpenAI-compatible root (e.g. https://host/v1); model is the served model
// id; maxTokens <= 0 falls back to the default budget; apiKey "" means a
// keyless endpoint.
func NewEnricher(url, model string, maxTokens int, apiKey string) (*Enricher, error) {
	if url == "" || model == "" {
		return nil, fmt.Errorf("enricher requires url and model")
	}
	if maxTokens <= 0 {
		maxTokens = enrichDefaultTokens
	}
	return &Enricher{url: strings.TrimRight(url, "/"), model: model, maxTokens: maxTokens, apiKey: apiKey}, nil
}

func enrichmentPrompt(title, description, repo string) string {
	return "You are triaging a Linear ticket" + repoContext(repo) + ". Given the title and description, write " +
		fmt.Sprintf("%d-%d", criteriaMin, criteriaMax) + " concrete acceptance criteria that verify the work is done. " +
		"Reply with ONLY a JSON array of strings, no prose.\n\nTitle: " + title + "\n\nDescription: " + description
}

func repoContext(repo string) string {
	if repo == "" {
		return ""
	}
	return " targeting the " + repo + " repository"
}

// Criteria returns the generated acceptance criteria. It consults the
// provider synchronously and extracts the one JSON array from the answer.
func (e *Enricher) Criteria(ctx context.Context, title, description, repo string) ([]string, error) {
	if strings.TrimSpace(title) == "" {
		return nil, fmt.Errorf("enrichment requires a non-empty issue title")
	}
	req := provider.Request{
		Model:     e.model,
		MaxTokens: e.maxTokens,
		Messages: []provider.Message{{
			Role:    "user",
			Content: enrichmentPrompt(title, description, repo),
		}},
	}
	ch, err := provider.NewOpenAI("", e.url, e.apiKey).Generate(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("enrichment provider: %w", err)
	}
	res := provider.Collect(ch)
	if res.Error != "" {
		return nil, fmt.Errorf("enrichment model: %s", res.Error)
	}
	if strings.TrimSpace(res.Content) == "" {
		return nil, fmt.Errorf("enrichment model returned no content")
	}
	return parseCriteria(res.Content)
}

// parseCriteria extracts the single JSON array of criteria from an answer
// that may be fenced or wrapped in prose, then bounds each item.
func parseCriteria(answer string) ([]string, error) {
	trimmed := strings.TrimSpace(answer)
	if idx := strings.Index(trimmed, "["); idx >= 0 {
		if end := strings.LastIndex(trimmed, "]"); end > idx {
			trimmed = trimmed[idx : end+1]
		}
	}
	var items []string
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return nil, fmt.Errorf("enrichment answer is not a JSON array: %w", err)
	}
	out := make([]string, 0, criteriaMax)
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if r := []rune(item); len(r) > criteriaMaxRunes {
			item = string(r[:criteriaMaxRunes])
		}
		out = append(out, item)
		if len(out) == criteriaMax {
			break
		}
	}
	if len(out) < criteriaMin {
		return nil, fmt.Errorf("enrichment answer carried fewer than %d usable criteria", criteriaMin)
	}
	return out, nil
}

func criteriaSection(criteria []string) string {
	b := strings.Builder{}
	b.WriteString("\n\n## Acceptance criteria\n")
	for _, c := range criteria {
		b.WriteString("\n- " + c)
	}
	return b.String()
}
