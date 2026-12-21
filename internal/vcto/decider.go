package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/agent"
	"github.com/Vala-Claims/temper/internal/config"
)

// DeciderKindStrandsHTTP names the only decider kind today: a local
// strands-decider serve process speaking the System One API
// (GET /health, POST /v1/systemone).
const DeciderKindStrandsHTTP = "strands-http"

// Decider is one resolved decider configuration entry.
type Decider struct {
	Kind       string
	URL        string
	Checkpoint string
}

// DeciderHealth is the honest status of the configured decider server,
// rendered from GET /health. Reachable means the server answered with a
// readable health body claiming status ok — anything else carries a reason.
// CheckpointMatches compares the served checkpoint against config; a
// mismatch is reported, never repaired or refused, so the operator can see
// exactly what is serving.
type DeciderHealth struct {
	Enabled           bool    `json:"enabled"`
	Reachable         bool    `json:"reachable"`
	Status            string  `json:"status,omitempty"`
	Model             string  `json:"model,omitempty"`
	Checkpoint        string  `json:"checkpoint,omitempty"`
	CheckpointMatches bool    `json:"checkpoint_matches,omitempty"`
	BaseModel         string  `json:"base_model,omitempty"`
	Device            string  `json:"device,omitempty"`
	Calibration       float64 `json:"calibration,omitempty"`
	Reason            string  `json:"reason,omitempty"`
}

// ResolveDecider returns one decider entry, whether the feature is enabled,
// and any configuration error. Absent configuration is disabled, not an
// error; an invalid entry is rejected loudly and never downgraded to
// disabled.
func ResolveDecider(cfg config.Config) (Decider, bool, error) {
	dec := cfg.VCTO.Decider
	if dec == nil {
		return Decider{}, false, nil
	}
	d := Decider{Kind: strings.TrimSpace(dec.Kind), URL: strings.TrimSpace(dec.URL), Checkpoint: strings.TrimSpace(dec.Checkpoint)}
	if d.Kind != DeciderKindStrandsHTTP {
		return Decider{}, true, fmt.Errorf("unknown vcto.decider kind %q: supported kind is %q", d.Kind, DeciderKindStrandsHTTP)
	}
	u, err := url.Parse(d.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Decider{}, true, fmt.Errorf("vcto.decider url %q is not a valid http(s) base URL", d.URL)
	}
	return d, true, nil
}

// ProbeDeciderHealth asks the configured server's /health endpoint. It is a
// pure read bounded by ctx (callers pass a deadline); a probe never sends
// questions or spends inference.
func ProbeDeciderHealth(ctx context.Context, d Decider) (DeciderHealth, error) {
	health := DeciderHealth{Enabled: true}
	base := strings.TrimSuffix(d.URL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		return health, fmt.Errorf("decider health request: %w", err)
	}
	var body struct {
		Status      string  `json:"status"`
		Model       string  `json:"model"`
		Checkpoint  string  `json:"checkpoint"`
		BaseModel   string  `json:"base_model"`
		Device      string  `json:"device"`
		Temperature float64 `json:"temperature"`
	}
	if err := deciderRoundTrip(ctx, http.DefaultClient, req, &body); err != nil {
		health.Reason = err.Error()
		return health, nil
	}
	if body.Status != "ok" {
		health.Reason = fmt.Sprintf("health endpoint reported status %q", body.Status)
		return health, nil
	}
	health.Reachable = true
	health.Status = body.Status
	health.Model = body.Model
	health.Checkpoint = body.Checkpoint
	health.BaseModel = body.BaseModel
	health.Device = body.Device
	health.Calibration = body.Temperature
	if body.Checkpoint != "" {
		health.CheckpointMatches = d.Checkpoint == "" || d.Checkpoint == body.Checkpoint
	}
	return health, nil
}

// DeciderNoul is a yes/no question. No confidence exists — with two outcomes
// the probability already is the uncertainty.
type DeciderNoul struct {
	Instructions string
}

// DeciderChoice picks one of N named options. Criteria maps option name to a
// description ("" for a bare label); fewer than two options are rejected
// client-side to fail fast before the round trip.
type DeciderChoice struct {
	Instructions string
	Criteria     map[string]string
}

// DeciderScore rates against an ordered rubric. Criteria is ascending:
// index 0 is the low end; two to ten levels are allowed.
type DeciderScore struct {
	Instructions string
	Criteria     []string
}

// DeciderQuestion is one named typed question about the shared state.
type DeciderQuestion struct {
	Name   string
	Noul   *DeciderNoul
	Choice *DeciderChoice
	Score  *DeciderScore
}

// DeciderAnswer is the server's answer for one question, kept sparse so a
// response that disagrees with the requested type fails verification instead
// of decoding as something plausible-but-wrong.
type DeciderAnswer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul,omitempty"`
	Choice        string             `json:"choice,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Confidence    *float64           `json:"confidence,omitempty"`
	Score         *float64           `json:"score,omitempty"`
	Legend        map[string]string  `json:"legend,omitempty"`
}

// DeciderResponse is the typed decode of one /v1/systemone response.
type DeciderResponse struct {
	Model   string
	Answers map[string]DeciderAnswer
}

// AskDecider sends one state with its typed questions. Questions are
// validated client-side (names, per-type invariants) so a malformed batch
// never reaches the server; the response must answer every requested name
// with the matching type or the round trip is an error — a silent partial
// answer is worse than a failed request.
func AskDecider(ctx context.Context, client *http.Client, d Decider, state string, questions []DeciderQuestion) (DeciderResponse, error) {
	if len(questions) == 0 {
		return DeciderResponse{}, fmt.Errorf("decider request needs at least one question")
	}
	payload := map[string]any{
		"state":     state,
		"questions": map[string]map[string]any{},
	}
	specs := payload["questions"].(map[string]map[string]any)
	seen := map[string]bool{}
	for _, q := range questions {
		name := strings.TrimSpace(q.Name)
		if name == "" || seen[name] {
			return DeciderResponse{}, fmt.Errorf("decider questions need unique non-empty names")
		}
		seen[name] = true
		switch {
		case q.Noul != nil:
			specs[name] = map[string]any{"type": "noul", "instructions": strings.TrimSpace(q.Noul.Instructions)}
		case q.Choice != nil:
			if len(q.Choice.Criteria) < 2 {
				return DeciderResponse{}, fmt.Errorf("decider choice %q requires at least two options", name)
			}
			criteria := map[string]any{}
			for opt, desc := range q.Choice.Criteria {
				criteria[opt] = desc
			}
			specs[name] = map[string]any{"type": "choice", "instructions": strings.TrimSpace(q.Choice.Instructions), "criteria": criteria}
		case q.Score != nil:
			if len(q.Score.Criteria) < 2 || len(q.Score.Criteria) > 10 {
				return DeciderResponse{}, fmt.Errorf("decider score %q requires two to ten levels", name)
			}
			specs[name] = map[string]any{"type": "score", "instructions": strings.TrimSpace(q.Score.Instructions), "criteria": q.Score.Criteria}
		default:
			return DeciderResponse{}, fmt.Errorf("decider question %q has no typed question body", name)
		}
	}
	buf, err := json.Marshal(payload)
	if err != nil {
		return DeciderResponse{}, err
	}
	base := strings.TrimSuffix(d.URL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/systemone", bytes.NewReader(buf))
	if err != nil {
		return DeciderResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	var envelope struct {
		Model   string                   `json:"model"`
		Answers map[string]DeciderAnswer `json:"answers"`
		Usage   map[string]int           `json:"usage"`
	}
	if err := deciderRoundTrip(ctx, client, req, &envelope); err != nil {
		return DeciderResponse{}, err
	}
	resp := DeciderResponse{Model: envelope.Model, Answers: envelope.Answers}
	for _, q := range questions {
		answer, ok := resp.Answers[q.Name]
		if !ok {
			return DeciderResponse{}, fmt.Errorf("decider response is missing an answer for %q", q.Name)
		}
		switch {
		case q.Noul != nil:
			if answer.Type != "noul" || answer.Noul == nil {
				return DeciderResponse{}, fmt.Errorf("decider answer for %q is not a noul answer", q.Name)
			}
		case q.Choice != nil:
			if answer.Type != "choice" || answer.Choice == "" || answer.Confidence == nil {
				return DeciderResponse{}, fmt.Errorf("decider answer for %q is not a complete choice answer", q.Name)
			}
		case q.Score != nil:
			if answer.Type != "score" || answer.Score == nil || answer.Confidence == nil {
				return DeciderResponse{}, fmt.Errorf("decider answer for %q is not a complete score answer", q.Name)
			}
		}
	}
	return resp, nil
}

// deciderRoundTrip runs one HTTP request and decodes the body into dest,
// converting every failure into an error that names the decider. A nil
// client falls back to the process default.
func deciderRoundTrip(ctx context.Context, client *http.Client, req *http.Request, dest any) error {
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("decider server did not answer: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("reading decider response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("decider server returned %s: %s", resp.Status, deciderSnippet(raw))
	}
	if json.Unmarshal(raw, dest) != nil {
		return fmt.Errorf("decider server response was not readable JSON")
	}
	return nil
}

func deciderSnippet(raw []byte) string {
	const max = 200
	if len(raw) > max {
		return string(raw[:max]) + "…"
	}
	return string(raw)
}

// TriageDeciderAdvisory is the optional advisory block a triage or assign
// preview attaches. Every field is display-only: it never feeds --apply,
// never satisfies a gate, and never overrides the operator's explicit
// mapping. Confidence and the full probability set are carried through so a
// too-close-to-call suggestion is visible as such.
type TriageDeciderAdvisory struct {
	SuggestedRepo string             `json:"suggested_repo,omitempty"`
	Confidence    float64            `json:"confidence,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Urgent        *float64           `json:"urgent,omitempty"`
}

// deciderAdvisoryTimeout bounds one advisory consultation; previews are
// operator-bound commands and must not hang on an unreachable server.
const deciderAdvisoryTimeout = 10 * time.Second

// TriageAdvisor is one resolved advisory consultation for a preview: the
// decider to ask, the option set it may pick from (already canonical
// lowercase OWNER/REPO, possibly empty for urgency-only consultations), and
// an injectable HTTP client for tests.
type TriageAdvisor struct {
	Decider     Decider
	Client      *http.Client
	RepoOptions []string
}

// NewTriageAdvisor validates advisory consultation inputs. Candidates must
// be valid OWNER/REPO strings (lowercased, deduplicated, ordered like
// enrollment); candidates below two leave the suggestion urgency-only.
func NewTriageAdvisor(d Decider, client *http.Client, candidates []string) (*TriageAdvisor, error) {
	adv := &TriageAdvisor{Decider: d, Client: client}
	for _, c := range candidates {
		repo := strings.ToLower(strings.TrimSpace(c))
		if !repoPattern.MatchString(repo) {
			return nil, fmt.Errorf("invalid decider repository candidate %q", c)
		}
		if !slices.Contains(adv.RepoOptions, repo) {
			adv.RepoOptions = append(adv.RepoOptions, repo)
		}
	}
	slices.Sort(adv.RepoOptions)
	return adv, nil
}

// TriageAdvisory asks the decider about one Linear issue: which declared
// repository candidate owns it, and whether the issue conveys urgency. The
// repo choice is only asked when at least two candidates are declared — a
// pool the gates never admitted is never scored. A suggested repository
// outside the declared set is an error, not a rendering, so the advisory
// only ever names options the operator declared. Any failure returns an
// error; preview callers translate that into an absent advisory block.
func TriageAdvisory(ctx context.Context, client *http.Client, d Decider, title, description string, repoOptions []string) (*TriageDeciderAdvisory, error) {
	state := strings.TrimSpace(title) + "\n\n" + strings.TrimSpace(description)
	if strings.TrimSpace(state) == "" {
		return nil, fmt.Errorf("advisory consultation needs the issue title or description")
	}
	// Canonicalize the candidate set exactly like enrollment, so the scored
	// option keys and the rendered suggestion share one canonical form
	// regardless of how the operator spelled the candidates.
	candidates := make([]string, 0, len(repoOptions))
	for _, repo := range repoOptions {
		if repo = strings.ToLower(strings.TrimSpace(repo)); repo != "" {
			candidates = append(candidates, repo)
		}
	}
	slices.Sort(candidates)
	candidates = slices.Compact(candidates)
	if ctx == nil {
		ctx = context.Background()
	}
	check, cancel := context.WithTimeout(ctx, deciderAdvisoryTimeout)
	defer cancel()
	questions := []DeciderQuestion{}
	if len(candidates) >= 2 {
		criteria := make(map[string]string, len(candidates))
		for _, repo := range candidates {
			criteria[repo] = ""
		}
		questions = append(questions, DeciderQuestion{Name: "repo", Choice: &DeciderChoice{Instructions: "Which repository should own this issue?", Criteria: criteria}})
	}
	questions = append(questions, DeciderQuestion{Name: "urgent", Noul: &DeciderNoul{Instructions: "Does this issue convey urgency?"}})
	resp, err := AskDecider(check, client, d, state, questions)
	if err != nil {
		return nil, err
	}
	adv := &TriageDeciderAdvisory{}
	if urgent := resp.Answers["urgent"].Noul; urgent != nil {
		adv.Urgent = urgent
	}
	if len(candidates) >= 2 {
		answer := resp.Answers["repo"]
		if answer.Choice == "" || answer.Confidence == nil {
			return nil, fmt.Errorf("decider returned an incomplete repository suggestion")
		}
		if !slices.Contains(candidates, answer.Choice) {
			return nil, fmt.Errorf("decider suggested repository %q outside the declared candidate set", answer.Choice)
		}
		adv.SuggestedRepo = answer.Choice
		adv.Confidence = *answer.Confidence
		adv.Probabilities = answer.Probabilities
	}
	return adv, nil
}

// DispatchDeciderAdvisory is the optional advisory block a dispatch preview
// attaches: which worker-and-model harness should run the job. Display-only
// — it never widens eligibility, never re-opens a refused worker, never
// touches reservations, and --worker stays the operator's authorization.
type DispatchDeciderAdvisory struct {
	SuggestedWorker string             `json:"suggested_worker,omitempty"`
	WorkerModel     string             `json:"worker_model,omitempty"`
	Agent           string             `json:"agent,omitempty"`
	Provider        string             `json:"provider,omitempty"`
	Confidence      float64            `json:"confidence,omitempty"`
	Probabilities   map[string]float64 `json:"probabilities,omitempty"`
}

// DispatchAdvisor is one resolved harness consultation for a dispatch
// preview: the decider to ask, the operator-declared model per candidate
// worker, the job context the consultation ranks against, and whether the
// operator confirmed Cursor models billed to the untracked add-on cap.
type DispatchAdvisor struct {
	Decider       Decider
	Client        *http.Client
	WorkerModels  map[string]string
	Goal          string
	CursorAddOnOK bool
}

// NewDispatchAdvisor validates harness consultation inputs. Every declared
// worker must be a valid worker ID with a non-empty model.
func NewDispatchAdvisor(d Decider, client *http.Client, models map[string]string, goal string, cursorAddOnOK bool) (*DispatchAdvisor, error) {
	if strings.TrimSpace(goal) == "" {
		return nil, fmt.Errorf("harness consultation needs the job context (--goal)")
	}
	advisor := &DispatchAdvisor{Decider: d, Client: client, WorkerModels: map[string]string{}, Goal: strings.TrimSpace(goal), CursorAddOnOK: cursorAddOnOK}
	for worker, model := range models {
		if !teamPattern.MatchString(worker) {
			return nil, fmt.Errorf("invalid harness candidate worker %q", worker)
		}
		if strings.TrimSpace(model) == "" {
			return nil, fmt.Errorf("harness candidate %q needs a model", worker)
		}
		advisor.WorkerModels[worker] = strings.TrimSpace(model)
	}
	return advisor, nil
}

// dispatchAskAdvisory is the injectable seam for the harness consultation so
// preview tests exercise the routing path without an HTTP server.
var dispatchAskAdvisory = defaultDispatchAskAdvisory

func defaultDispatchAskAdvisory(ctx context.Context, advisor *DispatchAdvisor, workers []WorkerStatus, eligibleIDs []string) (*DispatchDeciderAdvisory, error) {
	return DispatchAdvisory(ctx, advisor.Client, advisor, workers, eligibleIDs)
}

// DispatchAdvisory ranks the post-gate pool: options are only worker+model
// combos the eligibility gates admitted AND the operator declared a model
// for, with Cursor meter-class policy applied (add-on or unknown meter
// models are excluded unless the operator confirmed). The decider never
// sees a refused worker's name; a returned option outside the declared set
// is an error, not a rendering. Fewer than two viable options leave nothing
// to rank — the advisory renders nothing.
func DispatchAdvisory(ctx context.Context, client *http.Client, advisor *DispatchAdvisor, workers []WorkerStatus, eligibleIDs []string) (*DispatchDeciderAdvisory, error) {
	eligible := map[string]bool{}
	for _, id := range eligibleIDs {
		eligible[id] = true
	}
	lookup := map[string]WorkerStatus{}
	for _, w := range workers {
		lookup[w.ID] = w
	}
	options := []string{}
	byOption := map[string]WorkerStatus{}
	keys := make([]string, 0, len(advisor.WorkerModels))
	for worker := range advisor.WorkerModels {
		keys = append(keys, worker)
	}
	slices.Sort(keys)
	for _, worker := range keys {
		model := advisor.WorkerModels[worker]
		w, ok := lookup[worker]
		if !ok || !eligible[worker] {
			continue
		}
		if w.Agent == "cursor" && !advisor.CursorAddOnOK && agent.CursorModelMeter(model) != agent.CursorMeterPlan {
			continue
		}
		label := worker + ":" + model
		options = append(options, label)
		byOption[label] = w
	}
	if len(options) < 2 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	check, cancel := context.WithTimeout(ctx, deciderAdvisoryTimeout)
	defer cancel()
	resp, err := AskDecider(check, client, advisor.Decider, advisor.Goal, []DeciderQuestion{{
		Name: "harness",
		Choice: &DeciderChoice{Instructions: "Which worker and model harness should run this job?", Criteria: func() map[string]string {
			m := map[string]string{}
			for _, o := range options {
				m[o] = ""
			}
			return m
		}()},
	}})
	if err != nil {
		return nil, err
	}
	answer := resp.Answers["harness"]
	if answer.Choice == "" || answer.Confidence == nil {
		return nil, fmt.Errorf("decider returned an incomplete harness suggestion")
	}
	if !slices.Contains(options, answer.Choice) {
		return nil, fmt.Errorf("decider suggested harness %q outside the declared candidate set", answer.Choice)
	}
	w := byOption[answer.Choice]
	workerName, model, _ := strings.Cut(answer.Choice, ":")
	adv := &DispatchDeciderAdvisory{
		SuggestedWorker: workerName,
		WorkerModel:     model,
		Agent:           w.Agent,
		Provider:        w.Provider,
		Confidence:      *answer.Confidence,
		Probabilities:   answer.Probabilities,
	}
	return adv, nil
}
