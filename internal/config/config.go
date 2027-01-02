package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Temper    TemperSection       `yaml:"temper"`
	Providers map[string]Provider `yaml:"providers"`
	Agents    map[string]Agent    `yaml:"agents"`
	Arbiter   Arbiter             `yaml:"arbiter"`
	Reflex    Reflex              `yaml:"reflex"`
	Evaluator Evaluator           `yaml:"evaluator"`
	Workspace Workspace           `yaml:"workspace"`
	Shell     Shell               `yaml:"shell"`
	VCTO      VCTO                `yaml:"vcto,omitempty"`
}

// VCTO configures observe-only software factory commands.
type VCTO struct {
	DefaultRepo *string        `yaml:"default_repo,omitempty"`
	LinearTeams []string       `yaml:"linear_teams,omitempty"`
	Acceptance  VCTOAcceptance `yaml:"acceptance,omitempty"`
	Connectors  VCTOConnectors `yaml:"connectors,omitempty"`
	Decider     *VCTODecider   `yaml:"decider,omitempty"`
	Triage      *VCTOTriage    `yaml:"triage,omitempty"`
}

// VCTOTriage configures the headless triage sweep: how new Triage-status
// issues are routed, pointed, and enriched before moving to Todo. Absent
// means the sweep is disabled everywhere it could run.
type VCTOTriage struct {
	// DefaultOwner is the Linear user UUID every routed issue lands on
	// unless a route overrides it.
	DefaultOwner string `yaml:"default_owner,omitempty"`
	// DefaultEstimate is the Linear estimate written on swept issues when
	// no route overrides it. Valid values are the fib points in use: 1-5.
	DefaultEstimate int    `yaml:"default_estimate,omitempty"`
	DefaultRepo     string `yaml:"default_repo,omitempty"`
	// Routes map issues to a repository (and optionally override owner and
	// estimate) by project or label. First matching route wins; the
	// repository is what the sweep reports, it never guesses one.
	Routes []VCTOTriageRoute `yaml:"routes,omitempty"`
	// Enricher names the OpenAI-compatible model that drafts missing
	// acceptance criteria. Present means enabled; absent means issues
	// without criteria stay blocked in Triage.
	Enricher *VCTOTriageEnricher `yaml:"enricher,omitempty"`
}

// VCTOTriageRoute routes swept Triage issues carrying a project (name or ID)
// or a label (name) to their repository. Matching is case-insensitive and
// both matchers are optional; a route with both set requires both to hit.
type VCTOTriageRoute struct {
	Repo     string `yaml:"repo"`
	Owner    string `yaml:"owner,omitempty"`
	Estimate int    `yaml:"estimate,omitempty"`
	Project  string `yaml:"project,omitempty"`
	Label    string `yaml:"label,omitempty"`
}

// VCTOTriageEnricher declares the OpenAI-compatible endpoint that drafts
// acceptance criteria for sweep candidates. Keyless endpoints (like the DGX
// Spark tailnet URL) need no further settings; authenticated endpoints
// name the environment variable holding the bearer key via APIKeyEnv
// (the variable name only — the key itself never lives in config).
type VCTOTriageEnricher struct {
	URL       string `yaml:"url"`
	Model     string `yaml:"model"`
	MaxTokens int    `yaml:"max_tokens,omitempty"`
	APIKeyEnv string `yaml:"api_key_env,omitempty"`
}

// VCTODecider declares the optional local decision model Temper treats as
// advisory. Present means enabled; absent means every consumer renders its
// suggestions as absent — the decider never gates, blocks, or auto-acts.
// Kind is the discriminator; today only `strands-http` (a strands-decider
// serve process) exists, and richer kinds are one case in the resolver.
// URL is the http(s) base URL of the server; Checkpoint names the served
// checkpoint and is compared against the server's own /health report.
type VCTODecider struct {
	Kind       string `yaml:"kind"`
	URL        string `yaml:"url"`
	Checkpoint string `yaml:"checkpoint,omitempty"`
}

// VCTOConnectors names the third-party apps Temper can install via OAuth.
// Only non-secret values live here — tokens are stored in the platform
// credential store, never in config.
type VCTOConnectors struct {
	Slack SlackConnectorConfig `yaml:"slack,omitempty"`
}

// SlackConnectorConfig identifies the Slack app the connector installs.
// The client ID is public (it appears in the consent URL); the redirect
// host must match a redirect URL registered on that Slack app. The client
// secret is optional — Slack apps configured with one require it in the
// token exchange. Both live in local config (gitignored), never in code.
type SlackConnectorConfig struct {
	ClientID     string `yaml:"client_id,omitempty"`
	ClientSecret string `yaml:"client_secret,omitempty"`
	RedirectHost string `yaml:"redirect_host,omitempty"`
}

// VCTOAcceptance declares how Temper observes a deployed revision for each
// operator-named target. The map is keyed by the same label an acceptance
// bundle uses for its `before.target` / `after.target` fields so a bundle
// authored by any runner can be verified without hard-coded repo knowledge.
type VCTOAcceptance struct {
	Observers map[string]VCTODeploymentObserver `yaml:"observers,omitempty"`
}

// VCTODeploymentObserver is a pluggable attestation reader. `kind` is the
// discriminator; today only `gcp-iap-ssh-git` is implemented, but new kinds
// (Cloud Run revisions, Kubernetes deployments, HTTP health endpoints) can
// be added without changing any existing config.
type VCTODeploymentObserver struct {
	Kind       string `yaml:"kind"`
	Instance   string `yaml:"instance,omitempty"`
	Zone       string `yaml:"zone,omitempty"`
	Project    string `yaml:"project,omitempty"`
	SSHUser    string `yaml:"ssh_user,omitempty"`
	SSHUserEnv string `yaml:"ssh_user_env,omitempty"`
	RemotePath string `yaml:"remote_path,omitempty"`
	// Repository (OWNER/REPO) and Ref are used by kind: git-revision —
	// "merge is deploy" repositories released from the branch itself.
	Repository string `yaml:"repository,omitempty"`
	Ref        string `yaml:"ref,omitempty"`
}

type TemperSection struct {
	Budget     Budget     `yaml:"budget"`
	Preference Preference `yaml:"preference"`
}

type Budget struct {
	MaxCostPerTask float64 `yaml:"max_cost_per_task"`
}

type Preference struct {
	LocalFirst      bool   `yaml:"local_first"`
	DefaultProvider string `yaml:"default_provider,omitempty"`
}

type Provider struct {
	Type         string `yaml:"type"`
	URL          string `yaml:"url,omitempty"`
	CloudURL     string `yaml:"cloud_url,omitempty"`
	Key          string `yaml:"key,omitempty"`
	APIKey       string `yaml:"api_key,omitempty"`
	DefaultModel string `yaml:"default_model,omitempty"`
}

func (p Provider) AuthKey() string {
	if p.APIKey != "" {
		return p.APIKey
	}
	return p.Key
}

type Agent struct {
	Type    string `yaml:"type"`
	Command string `yaml:"command,omitempty"`
	// Exec-only fields (Type "exec"): argv templates rendered with
	// {prompt}, {session}, {model}, and {workspace} placeholders.
	Args       []string          `yaml:"args,omitempty"`
	ResumeArgs []string          `yaml:"resume_args,omitempty"`
	InjectArgs []string          `yaml:"inject_args,omitempty"`
	LogFile    string            `yaml:"log_file,omitempty"`
	Cap        AgentCapabilities `yaml:"capabilities,omitempty"`
}

// AgentCapabilities declares what a generic exec agent supports.
type AgentCapabilities struct {
	Tools         bool `yaml:"tools,omitempty"`
	Resume        bool `yaml:"resume,omitempty"`
	ModelOverride bool `yaml:"model_override,omitempty"`
}

type Arbiter struct {
	Policies []Policy `yaml:"policies"`
	// Escalation orders provider ids for stall-triggered fallback. Empty
	// means the default discovery order (honoring local-first).
	Escalation []string `yaml:"escalation,omitempty"`
}

type Policy struct {
	Match  map[string]string `yaml:"match"`
	Prefer PolicyPrefer      `yaml:"prefer"`
	// Allow/Deny are hard routing constraints over provider ids and agent
	// names. Deny wins over allow; both win over preferences and explicit
	// CLI selections. An empty allow list means "all except denied".
	// Match is reserved for future conditional policies and currently
	// ignored: allow/deny apply globally.
	AllowProviders []string `yaml:"allow_providers,omitempty"`
	DenyProviders  []string `yaml:"deny_providers,omitempty"`
	AllowAgents    []string `yaml:"allow_agents,omitempty"`
	DenyAgents     []string `yaml:"deny_agents,omitempty"`
}

type PolicyPrefer struct {
	Agent    string `yaml:"agent"`
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
}

const (
	ReflexHuman = "human"
	ReflexAuto  = "auto"
	// ReflexOff disables recovery interventions. Detection still runs and
	// emits events, but the ladder never fires.
	ReflexOff = "off"

	// DefaultJudgeModel is an Ollama-pullable tag for Liquid LFM2.5 2.6B Q4_K_M.
	DefaultJudgeModel = "oamazonasgabriel/lfm2.5-2.6b:q4_k_m-8gbGPU"
)

type Reflex struct {
	// SilenceTimeout marks an external agent stalled after this much
	// wall time with no new poll events. Zero disables silence detection.
	SilenceTimeout time.Duration   `yaml:"silence_timeout"`
	Mode           string          `yaml:"mode,omitempty"`
	Detectors      ReflexDetectors `yaml:"detectors"`
	Recovery       []RecoveryStep  `yaml:"recovery"`
	Judge          Judge           `yaml:"judge"`
	// RecoveryMaxAttempts bounds total ladder interventions per run.
	RecoveryMaxAttempts int `yaml:"recovery_max_attempts"`
	// RecoveryBackoffSeconds spaces consecutive interventions with
	// exponential backoff (1x, 2x, 4x...). Zero disables backoff.
	RecoveryBackoffSeconds int `yaml:"recovery_backoff_seconds"`
	// RecoverySummary attaches the bounded failed-attempt summary to each
	// recovery injection. Disable only to ablate or to recover the old
	// bare re-anchor prompt.
	RecoverySummary bool `yaml:"recovery_summary"`
}

func (r Reflex) EffectiveMode() string {
	switch strings.ToLower(strings.TrimSpace(r.Mode)) {
	case ReflexHuman:
		return ReflexHuman
	case ReflexOff:
		return ReflexOff
	default:
		return ReflexAuto
	}
}

type ReflexDetectors struct {
	RepeatedError   DetectorThresh  `yaml:"repeated_error"`
	ActionCycle     DetectorRep     `yaml:"action_cycle"`
	Stagnation      DetectorActions `yaml:"stagnation"`
	TokenBurn       DetectorThresh  `yaml:"token_burn"`
	Regression      DetectorFlag    `yaml:"regression"`
	RepoStagnation  DetectorActions `yaml:"repo_stagnation"`
	TestStagnation  DetectorThresh  `yaml:"test_stagnation"`
	CostBurn        DetectorCost    `yaml:"cost_burn"`
	PlanWithoutExec DetectorActions `yaml:"plan_without_exec"`
	EditOscillation DetectorFlag    `yaml:"edit_oscillation"`
}

type DetectorThresh struct {
	Threshold int `yaml:"threshold"`
}

type DetectorRep struct {
	Repetitions int `yaml:"repetitions"`
}

type DetectorActions struct {
	Actions int `yaml:"actions"`
}

type DetectorFlag struct {
	Enabled bool `yaml:"enabled"`
}

// DetectorCost fires once cumulative session spend reaches USD.
// Zero disables the detector.
type DetectorCost struct {
	USD float64 `yaml:"usd"`
}

type RecoveryStep struct {
	After  string `yaml:"after"`
	Action string `yaml:"action"`
	// MaxAttempts caps how often this action fires per run. Zero means one.
	MaxAttempts int `yaml:"max_attempts,omitempty"`
}

type Judge struct {
	Enabled  *bool  `yaml:"enabled,omitempty"`
	Model    string `yaml:"model"`
	Endpoint string `yaml:"endpoint"`
	AutoPull bool   `yaml:"auto_pull"`
}

func (j Judge) EffectiveEnabled() bool {
	if j.Enabled != nil {
		return *j.Enabled
	}
	return true
}

type Evaluator struct {
	Test    string `yaml:"test"`
	Compile string `yaml:"compile"`
}

type Workspace struct {
	Root string `yaml:"root"`
	// BranchPrefix namespaces Temper worktree branches (default "temper/").
	BranchPrefix string `yaml:"branch_prefix,omitempty"`
	// BaseBranch pins the branch new task branches fork from.
	// Empty means auto: origin/HEAD, then main/master, then HEAD.
	BaseBranch string `yaml:"base_branch,omitempty"`
}

type Shell struct {
	Timeout time.Duration `yaml:"timeout"`
	Deny    []string      `yaml:"deny"`
	// Policy decides shell commands that match neither Allow nor Deny:
	// "allow" (default), "deny", or "ask" (gated on the run approval channel).
	Policy string `yaml:"policy"`
	// Allow lists command prefixes that always run, even in deny mode.
	Allow []string `yaml:"allow"`
	// EnvAllow lists the only environment variables a shell command sees.
	// Empty uses the built-in safe set.
	EnvAllow []string `yaml:"env_allow"`
	// Secrets lists exact key values redacted from tool output and
	// evaluator artifacts before storage.
	Secrets []string `yaml:"secrets"`
}

type Flags struct {
	Plain    bool
	Debug    bool
	Config   string
	Agent    string
	Provider string
	Model    string
	Session  string
	Branch   string
	Base     string
}

type Loaded struct {
	Config  Config
	Sources map[string]string
	Files   []string
}

func Defaults() Config {
	return Config{
		Temper: TemperSection{
			Budget: Budget{MaxCostPerTask: 5.00},
			Preference: Preference{
				LocalFirst:      false,
				DefaultProvider: "ollama-cloud",
			},
		},
		Providers: map[string]Provider{
			"ollama-cloud": {Type: "ollama", URL: "https://ollama.com", CloudURL: "https://ollama.com"},
			"ollama":       {Type: "ollama", URL: "http://localhost:11434", CloudURL: "https://ollama.com"},
			"local-mlx":    {Type: "omlx", URL: "http://localhost:8000"},
			"anthropic":    {Type: "anthropic"},
			"openai":       {Type: "openai"},
			"gemini":       {Type: "gemini"},
			"openrouter":   {Type: "openrouter"},
		},
		Agents: map[string]Agent{
			"native":   {Type: "temper"},
			"hermes":   {Type: "hermes"},
			"opencode": {Type: "opencode"},
			"muse":     {Type: "muse"},
			"goose":    {Type: "goose"},
			"claude":   {Type: "claude-code"},
			"codex":    {Type: "codex"},
			"cursor":   {Type: "cursor"},
		},
		Reflex: Reflex{
			SilenceTimeout: 90 * time.Second,
			Mode:           ReflexAuto,
			Detectors: ReflexDetectors{
				RepeatedError:   DetectorThresh{Threshold: 3},
				ActionCycle:     DetectorRep{Repetitions: 2},
				Stagnation:      DetectorActions{Actions: 6},
				TokenBurn:       DetectorThresh{Threshold: 20000},
				Regression:      DetectorFlag{Enabled: true},
				RepoStagnation:  DetectorActions{Actions: 4},
				TestStagnation:  DetectorThresh{Threshold: 3},
				CostBurn:        DetectorCost{},
				PlanWithoutExec: DetectorActions{Actions: 3},
				EditOscillation: DetectorFlag{Enabled: true},
			},
			Recovery: []RecoveryStep{
				{After: "first_stall", Action: "replan"},
				{After: "second_stall", Action: "critic"},
				{After: "third_stall", Action: "switch_model"},
				{After: "fourth_stall", Action: "switch_agent"},
				{After: "fifth_stall", Action: "rollback"},
				{After: "sixth_stall", Action: "fork"},
				{After: "exhausted", Action: "human"},
			},
			RecoveryMaxAttempts:    10,
			RecoveryBackoffSeconds: 0,
			RecoverySummary:        true,
			Judge: Judge{
				Enabled:  boolPtr(true),
				Model:    DefaultJudgeModel,
				AutoPull: true,
			},
		},
		Evaluator: Evaluator{},
		Workspace: Workspace{Root: "."},
		Shell:     Shell{Timeout: 60 * time.Second, Policy: "allow"},
	}
}

func Load(flags Flags) (*Loaded, error) {
	cfg := Defaults()
	sources := flattenSources(cfg, "default")
	var files []string

	for _, p := range userPaths() {
		if err := mergeFile(&cfg, sources, p); err == nil {
			files = append(files, p)
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("load %s: %w", p, err)
		}
	}
	for _, p := range projectPaths() {
		if err := mergeFile(&cfg, sources, p); err == nil {
			files = append(files, p)
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("load %s: %w", p, err)
		}
	}
	if flags.Config != "" {
		if err := mergeFile(&cfg, sources, flags.Config); err != nil {
			return nil, fmt.Errorf("load %s: %w", flags.Config, err)
		}
		files = append(files, flags.Config)
	}

	applyEnv(&cfg, sources)
	applyFlags(&cfg, flags, sources)

	if cfg.Workspace.Root == "" {
		cfg.Workspace.Root = "."
	}
	if cfg.Shell.Timeout == 0 {
		cfg.Shell.Timeout = 60 * time.Second
	}
	return &Loaded{Config: cfg, Sources: sources, Files: files}, nil
}

func userPaths() []string {
	home, _ := os.UserHomeDir()
	var out []string
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		out = append(out, filepath.Join(xdg, "temper", "temper.yaml"))
	} else if home != "" {
		out = append(out, filepath.Join(home, ".config", "temper", "temper.yaml"))
	}
	if home != "" {
		out = append(out, filepath.Join(home, ".temper.yaml"))
	}
	return out
}

func projectPaths() []string {
	if _, err := os.Stat("temper.yaml"); err == nil {
		return []string{"temper.yaml"}
	}
	if _, err := os.Stat(".temper/config.yaml"); err == nil {
		return []string{".temper/config.yaml"}
	}
	return nil
}

func mergeFile(cfg *Config, sources map[string]string, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var overlay map[string]any
	if err := yaml.Unmarshal(raw, &overlay); err != nil {
		return err
	}
	base := toMap(*cfg)
	deepMerge(base, overlay)
	merged, err := yaml.Marshal(base)
	if err != nil {
		return err
	}
	var next Config
	if err := yaml.Unmarshal(merged, &next); err != nil {
		return err
	}
	*cfg = next
	markSources(overlay, "", path, sources)
	return nil
}

func applyEnv(cfg *Config, sources map[string]string) {
	if v := os.Getenv("TEMPER_AGENT"); v != "" {
		if cfg.Arbiter.Policies == nil {
			cfg.Arbiter.Policies = nil
		}
		sources["flags.agent"] = "env:TEMPER_AGENT"
		setSelected(cfg, "agent", v)
	}
	if v := os.Getenv("TEMPER_PROVIDER"); v != "" {
		sources["flags.provider"] = "env:TEMPER_PROVIDER"
		setSelected(cfg, "provider", v)
	}
	if v := os.Getenv("TEMPER_MODEL"); v != "" {
		sources["flags.model"] = "env:TEMPER_MODEL"
		setSelected(cfg, "model", v)
	}
	if v := os.Getenv("TEMPER_BUDGET"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			cfg.Temper.Budget.MaxCostPerTask = f
			sources["temper.budget.max_cost_per_task"] = "env:TEMPER_BUDGET"
		}
	}
	if v := os.Getenv("OPENAI_API_KEY"); v != "" {
		p := cfg.Providers["openai"]
		p.Type = first(p.Type, "openai")
		p.Key = v
		if cfg.Providers == nil {
			cfg.Providers = map[string]Provider{}
		}
		cfg.Providers["openai"] = p
		sources["providers.openai.key"] = "env:OPENAI_API_KEY"
	}
	if v := os.Getenv("ANTHROPIC_API_KEY"); v != "" {
		p := cfg.Providers["anthropic"]
		p.Type = first(p.Type, "anthropic")
		p.Key = v
		if cfg.Providers == nil {
			cfg.Providers = map[string]Provider{}
		}
		cfg.Providers["anthropic"] = p
		sources["providers.anthropic.key"] = "env:ANTHROPIC_API_KEY"
	}
	if v := os.Getenv("GEMINI_API_KEY"); v != "" {
		p := cfg.Providers["gemini"]
		p.Type = first(p.Type, "gemini")
		p.Key = v
		if cfg.Providers == nil {
			cfg.Providers = map[string]Provider{}
		}
		cfg.Providers["gemini"] = p
		sources["providers.gemini.key"] = "env:GEMINI_API_KEY"
	}
	if v := os.Getenv("OLLAMA_API_KEY"); v != "" {
		if cfg.Providers == nil {
			cfg.Providers = map[string]Provider{}
		}
		for _, name := range []string{"ollama", "ollama-cloud"} {
			p := cfg.Providers[name]
			p.Type = first(p.Type, "ollama")
			p.Key = v
			p.APIKey = v
			if name == "ollama-cloud" && p.URL == "" {
				p.URL = "https://ollama.com"
			}
			if p.CloudURL == "" {
				p.CloudURL = "https://ollama.com"
			}
			cfg.Providers[name] = p
			sources["providers."+name+".api_key"] = "env:OLLAMA_API_KEY"
		}
	}
	if v := os.Getenv("TEMPER_JUDGE"); v != "" {
		on := parseBoolish(v)
		cfg.Reflex.Judge.Enabled = &on
		sources["reflex.judge.enabled"] = "env:TEMPER_JUDGE"
	}
	if v := os.Getenv("TEMPER_JUDGE_MODEL"); v != "" {
		cfg.Reflex.Judge.Model = v
		sources["reflex.judge.model"] = "env:TEMPER_JUDGE_MODEL"
	}
	if v := os.Getenv("TEMPER_JUDGE_ENDPOINT"); v != "" {
		cfg.Reflex.Judge.Endpoint = v
		sources["reflex.judge.endpoint"] = "env:TEMPER_JUDGE_ENDPOINT"
	}
}

func boolPtr(v bool) *bool { return &v }

func parseBoolish(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

func applyFlags(cfg *Config, flags Flags, sources map[string]string) {
	if flags.Agent != "" {
		setSelected(cfg, "agent", flags.Agent)
		sources["flags.agent"] = "flag:--agent"
	}
	if flags.Provider != "" {
		setSelected(cfg, "provider", flags.Provider)
		sources["flags.provider"] = "flag:--provider"
	}
	if flags.Model != "" {
		setSelected(cfg, "model", flags.Model)
		sources["flags.model"] = "flag:--model"
	}
	if flags.Plain {
		sources["flags.plain"] = "flag:--plain"
	}
	if flags.Debug {
		sources["flags.debug"] = "flag:--debug"
	}
}

func setSelected(cfg *Config, key, value string) {
	if len(cfg.Arbiter.Policies) == 0 {
		cfg.Arbiter.Policies = []Policy{{Prefer: PolicyPrefer{}}}
	}
	p := cfg.Arbiter.Policies[0]
	switch key {
	case "agent":
		p.Prefer.Agent = value
	case "provider":
		p.Prefer.Provider = value
	case "model":
		p.Prefer.Model = value
	}
	cfg.Arbiter.Policies[0] = p
}

func Selected(cfg Config) (agent, provider, model string) {
	if len(cfg.Arbiter.Policies) > 0 {
		p := cfg.Arbiter.Policies[0].Prefer
		return p.Agent, p.Provider, p.Model
	}
	return "", "", ""
}

func (c Config) YAML() (string, error) {
	b, err := yaml.Marshal(c)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func flattenSources(cfg Config, src string) map[string]string {
	out := map[string]string{}
	markSources(toMap(cfg), "", src, out)
	return out
}

func markSources(v any, prefix, src string, out map[string]string) {
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 && prefix != "" {
			out[prefix] = src
			return
		}
		for k, child := range t {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			markSources(child, p, src, out)
		}
	default:
		if prefix != "" {
			out[prefix] = src
		}
	}
}

func toMap(cfg Config) map[string]any {
	b, _ := yaml.Marshal(cfg)
	var m map[string]any
	_ = yaml.Unmarshal(b, &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func deepMerge(dst, src map[string]any) {
	for k, sv := range src {
		if sm, ok := sv.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				deepMerge(dm, sm)
				continue
			}
		}
		dst[k] = sv
	}
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func DataDir(root string) string {
	return filepath.Join(root, ".temper")
}

func (c Config) WorkspaceRoot() (string, error) {
	root := c.Workspace.Root
	if root == "" {
		root = "."
	}
	return filepath.Abs(root)
}

func Redact(cfg Config) Config {
	out := cfg
	out.Providers = map[string]Provider{}
	for k, p := range cfg.Providers {
		if p.Key != "" {
			p.Key = strings.Repeat("*", 8)
		}
		if p.APIKey != "" {
			p.APIKey = strings.Repeat("*", 8)
		}
		out.Providers[k] = p
	}
	return out
}
