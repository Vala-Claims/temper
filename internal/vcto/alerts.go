package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Alerts are read-only by default. Apply records incident state and delivers
// one message per destination; it never merges, releases a claim or retries a
// write. The detector only sees controlled fields, never PR titles or bodies.
const (
	alertKindBlocked       = "merge_blocked"
	alertKindStaleChange   = "stale_change_request"
	alertKindStuckClaim    = "stuck_claim"
	alertKindWorkerFailure = "worker_failure"
	alertKindDeployFailure = "deploy_failure"
	alertKindScanStalled   = "scan_stalled"
	alertKindBaseline      = "_baseline"
	alertDefaultRepeat     = 24 * time.Hour
	alertMaxBlockers       = 5
	alertMaxSubjectLength  = 200
	alertMaxDetailLength   = 400
	alertDefaultBlocked    = 30 * time.Minute
	alertDefaultStuck      = 30 * time.Minute
	alertDefaultStalled    = 10 * time.Minute
	alertDefaultRecent     = 24 * time.Hour
)

// AlertDestination is one opt-in delivery target. Slack targets are channel
// IDs; Telegram targets are numeric chat IDs. Both are validated before use.
type AlertDestination struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
}

// AlertPolicy is the private operator policy for one repository. It never
// grants merge authority and holds no credentials.
type AlertPolicy struct {
	Repo                string             `json:"repo"`
	BlockedAfterSeconds int                `json:"blocked_after_seconds,omitempty"`
	StuckAfterSeconds   int                `json:"stuck_after_seconds,omitempty"`
	StalledAfterSeconds int                `json:"stalled_after_seconds,omitempty"`
	RepeatAfterSeconds  int                `json:"repeat_after_seconds,omitempty"`
	RecentWindowSeconds int                `json:"recent_window_seconds,omitempty"`
	Destinations        []AlertDestination `json:"destinations"`
}

// validate checks the policy. A destination is required to deliver, not to
// preview: an operator can inspect conditions before naming a channel.
func (p *AlertPolicy) validate(repo string, apply bool) error {
	if p == nil || strings.TrimSpace(p.Repo) == "" || !strings.EqualFold(p.Repo, repo) {
		return fmt.Errorf("require an enrolled repository in the alert policy")
	}
	if apply && len(p.Destinations) == 0 {
		return fmt.Errorf("require at least one alert destination")
	}
	seen := map[string]bool{}
	for _, d := range p.Destinations {
		switch strings.ToLower(strings.TrimSpace(d.Kind)) {
		case "slack":
			if !slackChannel.MatchString(d.Target) {
				return fmt.Errorf("invalid Slack channel ID")
			}
		case "telegram":
			if !telegramChat.MatchString(d.Target) {
				return fmt.Errorf("invalid Telegram chat ID")
			}
		default:
			return fmt.Errorf("unsupported alert destination kind")
		}
		key := strings.ToLower(d.Kind) + ":" + d.Target
		if seen[key] {
			return fmt.Errorf("duplicate alert destination")
		}
		seen[key] = true
	}
	return nil
}

func (p *AlertPolicy) blockedAfter() time.Duration {
	if p.BlockedAfterSeconds > 0 {
		return time.Duration(p.BlockedAfterSeconds) * time.Second
	}
	return alertDefaultBlocked
}

func (p *AlertPolicy) stuckAfter() time.Duration {
	if p.StuckAfterSeconds > 0 {
		return time.Duration(p.StuckAfterSeconds) * time.Second
	}
	return alertDefaultStuck
}

func (p *AlertPolicy) stalledAfter() time.Duration {
	if p.StalledAfterSeconds > 0 {
		return time.Duration(p.StalledAfterSeconds) * time.Second
	}
	return alertDefaultStalled
}

// recentWindow bounds how far back a one-shot event may be reported. A
// worker that failed last week is history; a failure minutes ago is news.
func (p *AlertPolicy) recentWindow() time.Duration {
	if p.RecentWindowSeconds > 0 {
		return time.Duration(p.RecentWindowSeconds) * time.Second
	}
	return alertDefaultRecent
}

func (p *AlertPolicy) repeatAfter() time.Duration {
	if p.RepeatAfterSeconds > 0 {
		return time.Duration(p.RepeatAfterSeconds) * time.Second
	}
	return alertDefaultRepeat
}

// Alert is one detected condition. State is new, active, notified, failed or
// cleared; detail carries only controlled reasons.
type Alert struct {
	Kind       string    `json:"kind"`
	Subject    string    `json:"subject"`
	Detail     string    `json:"detail,omitempty"`
	PR         int       `json:"pr,omitempty"`
	Head       string    `json:"head,omitempty"`
	Link       string    `json:"link,omitempty"`
	FirstSeen  time.Time `json:"first_seen"`
	AgeSeconds int64     `json:"age_seconds"`
	Due        bool      `json:"due"`
	State      string    `json:"state"`
	Event      bool      `json:"event,omitempty"`
	Baseline   bool      `json:"baseline,omitempty"`
	Recurrence bool      `json:"recurrence,omitempty"`
	Delivered  []string  `json:"delivered,omitempty"`
	Recovered  bool      `json:"recovered,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// AlertReport is one detection pass.
type AlertReport struct {
	Repo   string    `json:"repo"`
	Mode   string    `json:"mode"`
	Now    time.Time `json:"now"`
	Alerts []Alert   `json:"alerts"`
}

// AlertOptions names the evidence sources for one pass.
type AlertOptions struct {
	Repo          string
	DB            string
	State         string
	Policy        *AlertPolicy
	Apply         bool
	SlackToken    string
	TelegramToken string
	Now           time.Time

	// Test seams. A nil runner uses the gh CLI; a nil poster uses the
	// configured destinations.
	run    ghRunner
	poster alertPoster
}

type alertPR struct {
	Number           int    `json:"number"`
	Head             string `json:"headRefOid"`
	ReviewDecision   string `json:"reviewDecision"`
	MergeStateStatus string `json:"mergeStateStatus"`
	IsDraft          bool   `json:"isDraft"`
	UpdatedAt        string `json:"updatedAt"`
	Checks           []struct {
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	} `json:"statusCheckRollup"`
}

type alertRun struct {
	ID           int64  `json:"databaseId"`
	WorkflowName string `json:"workflowName"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	URL          string `json:"url"`
	CreatedAt    string `json:"createdAt"`
	HeadSHA      string `json:"headSha"`
}

// createdAt parses the run time. An unparsable time is unknown, never now.
func (r alertRun) createdAt() (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(r.CreatedAt))
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

// alertInputs is the pure evidence set a pass reasons about.
type alertInputs struct {
	PRs              []alertPR
	Claims           []DispatchClaim
	Deploys          []alertRun
	HeartbeatPresent bool
	HeartbeatAt      time.Time
	HeartbeatError   string
}

// DetectAlerts runs one detection pass. Preview never writes and never sends.
func DetectAlerts(ctx context.Context, o AlertOptions) (AlertReport, error) {
	now := o.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	mode := "preview"
	if o.Apply {
		mode = "apply"
	}
	report := AlertReport{Repo: o.Repo, Mode: mode, Now: now, Alerts: []Alert{}}
	if err := o.Policy.validate(o.Repo, o.Apply); err != nil {
		return report, err
	}
	if o.Apply && o.SlackToken == "" && o.TelegramToken == "" {
		return report, fmt.Errorf("a Slack or Telegram token is required when --apply is set")
	}
	scope, err := Enroll([]string{o.Repo}, []string{"alerts"})
	if err != nil {
		return report, err
	}
	run := o.run
	if run == nil {
		run = func(ctx context.Context, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, "gh", args...).Output()
		}
	}
	inputs := alertInputs{}
	prs, err := readAlertPRs(ctx, o.Repo, run)
	if err != nil {
		return report, err
	}
	inputs.PRs = prs
	deploys, err := readAlertDeploys(ctx, o.Repo, run)
	if err != nil {
		return report, err
	}
	inputs.Deploys = deploys
	claims, err := readAlertClaims(ctx, o.DB, o.Repo)
	if err != nil {
		return report, err
	}
	inputs.Claims = claims
	beat, present, err := readHeartbeat(o.State)
	if err != nil {
		inputs.HeartbeatError = err.Error()
	} else {
		inputs.HeartbeatPresent = present
		inputs.HeartbeatAt = beat
	}
	conditions := buildAlertConditions(now, o.Policy, inputs)
	states, err := readAlertStates(ctx, o.DB, scope)
	if err != nil {
		return report, err
	}
	// The first pass after enabling is a baseline: it records what is
	// already true without sending it. Enabling alerts must not replay
	// yesterday's failures.
	baseline := !states[alertStateKey(alertKindBaseline, "alerts")].Notified
	for _, c := range conditions {
		key := alertStateKey(c.Kind, c.Subject)
		st := states[key]
		first := c.FirstSeen
		alert := Alert{
			Kind: c.Kind, Subject: c.Subject, Detail: c.Detail, PR: c.PR, Head: c.Head, Link: c.Link,
			FirstSeen: first.UTC(), State: "new",
		}
		switch {
		case c.Event:
			// A one-shot fact is reported once, at the moment it is
			// first observed. It never repeats and never recovers.
			if first.IsZero() {
				first = now
			}
			alert.Event = true
			switch {
			case st.Notified:
				alert.State = "notified"
			case baseline:
				alert.State = "baseline"
				alert.Baseline = true
			default:
				alert.State = "new"
				alert.Due = true
			}
		case st.Active:
			// An open incident keeps its first-seen time and stays
			// suppressed until the repeat window elapses.
			if st.FirstSeen.After(first) {
				first = st.FirstSeen
			}
			alert.State = "active"
			alert.Due = now.Sub(first) >= c.Threshold &&
				(st.LastNotified.IsZero() || now.Sub(st.LastNotified) >= o.Policy.repeatAfter())
		case st.Notified:
			// A verified recovery ended the last incident. A recurrence
			// is a fresh incident: it ages from now and notifies again.
			first = now
			alert.State = "new"
			alert.Recurrence = true
			alert.Due = now.Sub(first) >= c.Threshold
		default:
			first = now
			alert.State = "new"
			alert.Due = now.Sub(first) >= c.Threshold
		}
		alert.FirstSeen = first.UTC()
		alert.AgeSeconds = int64(now.Sub(first) / time.Second)
		report.Alerts = append(report.Alerts, alert)
	}
	// Conditions that disappeared end their incident. A one-shot event
	// simply ages out of the window; that is not a recovery.
	for key, st := range states {
		if !st.Active || isAlertEventKind(st.Kind) {
			continue
		}
		if !hasCondition(conditions, key) {
			report.Alerts = append(report.Alerts, Alert{
				Kind: st.Kind, Subject: st.Subject, State: "cleared", Recovered: true,
				FirstSeen: st.FirstSeen.UTC(), AgeSeconds: int64(now.Sub(st.FirstSeen) / time.Second),
			})
		}
	}
	sortAlerts(report.Alerts)
	if !o.Apply {
		return report, nil
	}
	return report, deliverAlerts(ctx, o, scope, report, states)
}

var zeroTime = time.Time{}

// alertCondition is one detected condition. An event is a one-shot fact — a
// worker that failed, a deployment that broke. A state is a condition that
// persists — a blocked pull request, a stuck claim, a stalled scanner.
type alertCondition struct {
	Kind      string
	Subject   string
	Detail    string
	PR        int
	Head      string
	Link      string
	Threshold time.Duration
	FirstSeen time.Time
	Event     bool
}

func hasCondition(conditions []alertCondition, key string) bool {
	for _, c := range conditions {
		if alertStateKey(c.Kind, c.Subject) == key {
			return true
		}
	}
	return false
}

func alertStateKey(kind, subject string) string { return kind + "\x00" + subject }

// isAlertEventKind reports whether a kind is a one-shot fact rather than a
// persistent condition.
func isAlertEventKind(kind string) bool {
	return kind == alertKindWorkerFailure || kind == alertKindDeployFailure
}

func sortAlerts(alerts []Alert) {
	for i := 1; i < len(alerts); i++ {
		for j := i; j > 0 && alertLess(alerts[j], alerts[j-1]); j-- {
			alerts[j], alerts[j-1] = alerts[j-1], alerts[j]
		}
	}
}

func alertLess(a, b Alert) bool {
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	return a.Subject < b.Subject
}

// buildAlertConditions is the pure detector. It never reads a clock, a
// network or a ledger.
func buildAlertConditions(now time.Time, policy *AlertPolicy, in alertInputs) []alertCondition {
	out := []alertCondition{}
	blockedAfter := policy.blockedAfter()
	stuckAfter := policy.stuckAfter()
	stalledAfter := policy.stalledAfter()
	recentWindow := policy.recentWindow()
	for _, p := range in.PRs {
		if p.Number < 1 || p.IsDraft {
			continue
		}
		if p.ReviewDecision == "CHANGES_REQUESTED" {
			out = append(out, alertCondition{
				Kind: alertKindStaleChange, Subject: fmt.Sprintf("pr#%d", p.Number), PR: p.Number, Head: p.Head,
				Detail: "changes requested at the current head", Threshold: blockedAfter,
			})
		}
		if reasons := alertBlockerReasons(p); len(reasons) > 0 {
			out = append(out, alertCondition{
				Kind: alertKindBlocked, Subject: fmt.Sprintf("pr#%d", p.Number), PR: p.Number, Head: p.Head,
				Detail: strings.Join(reasons, "; "), Threshold: blockedAfter,
			})
		}
	}
	for _, c := range in.Claims {
		subject := "claim:" + c.Job
		if c.Held {
			expired := !c.LeaseUntil.After(now)
			held := c.HeldSince
			if !c.HeldSinceKnown {
				held = zeroTime
			}
			if expired || (!held.IsZero() && now.Sub(held) >= stuckAfter) {
				detail := "held claim beyond the worker deadline"
				if expired {
					detail = "held claim with an expired lease"
				}
				out = append(out, alertCondition{Kind: alertKindStuckClaim, Subject: subject,
					Detail: detail, Threshold: stuckAfter})
			}
			continue
		}
		outcome := strings.ToLower(c.Outcome)
		if c.Outcome != "" && (strings.Contains(outcome, "fail") || strings.Contains(outcome, "timeout")) {
			// A finished claim is permanent audit history. Only a
			// failure recorded inside the recent window is news; an
			// unknown finish time is never reported.
			if !c.FinishedAtKnown || now.Sub(c.FinishedAt) > recentWindow {
				continue
			}
			out = append(out, alertCondition{Kind: alertKindWorkerFailure, Subject: subject,
				Detail: "worker failed or timed out", Threshold: 0, Event: true,
				FirstSeen: c.FinishedAt})
		}
	}
	for _, r := range in.Deploys {
		if !strings.Contains(strings.ToLower(r.WorkflowName), "deploy") {
			continue
		}
		if strings.EqualFold(r.Conclusion, "failure") || strings.EqualFold(r.Conclusion, "timed_out") {
			created, known := r.createdAt()
			if !known || now.Sub(created) > recentWindow {
				continue
			}
			out = append(out, alertCondition{Kind: alertKindDeployFailure,
				Subject: fmt.Sprintf("run:%d", r.ID), Detail: "main deployment failed",
				Link: r.URL, Threshold: 0, Event: true, FirstSeen: created})
		}
	}
	switch {
	case in.HeartbeatError != "":
		out = append(out, alertCondition{Kind: alertKindScanStalled, Subject: "watcher",
			Detail: "watcher heartbeat is unreadable", Threshold: stalledAfter})
	case !in.HeartbeatPresent:
		out = append(out, alertCondition{Kind: alertKindScanStalled, Subject: "watcher",
			Detail: "no watcher heartbeat recorded", Threshold: stalledAfter})
	case now.Sub(in.HeartbeatAt) >= stalledAfter:
		out = append(out, alertCondition{Kind: alertKindScanStalled, Subject: "watcher",
			Detail: "watcher has not reported a successful scan", Threshold: stalledAfter})
	}
	return out
}

func alertBlockerReasons(p alertPR) []string {
	reasons := []string{}
	failing := 0
	pending := 0
	for _, c := range p.Checks {
		status := strings.ToLower(c.Status)
		conclusion := strings.ToLower(c.Conclusion)
		switch {
		case conclusion == "failure" || conclusion == "timed_out" || conclusion == "cancelled":
			failing++
		case status != "completed":
			pending++
		}
	}
	if failing > 0 {
		reasons = append(reasons, fmt.Sprintf("%d failing checks", failing))
	}
	if pending > 0 {
		reasons = append(reasons, fmt.Sprintf("%d pending checks", pending))
	}
	if strings.EqualFold(p.MergeStateStatus, "BLOCKED") && failing == 0 && pending == 0 {
		reasons = append(reasons, "merge is blocked by repository rules")
	}
	if len(reasons) > alertMaxBlockers {
		reasons = reasons[:alertMaxBlockers]
	}
	return reasons
}

func readAlertPRs(ctx context.Context, repo string, run ghRunner) ([]alertPR, error) {
	raw, err := run(ctx, "pr", "list", "-R", "github.com/"+repo, "--state", "open", "--limit", "100",
		"--json", "number,headRefOid,reviewDecision,mergeStateStatus,isDraft,updatedAt,statusCheckRollup")
	if err != nil {
		return nil, fmt.Errorf("list pull requests: %w", err)
	}
	var prs []alertPR
	if err := json.Unmarshal(raw, &prs); err != nil {
		return nil, fmt.Errorf("invalid pull request list: %w", err)
	}
	return prs, nil
}

func readAlertDeploys(ctx context.Context, repo string, run ghRunner) ([]alertRun, error) {
	raw, err := run(ctx, "run", "list", "-R", "github.com/"+repo, "--branch", "main", "--limit", "50",
		"--json", "databaseId,workflowName,status,conclusion,url,createdAt,headSha")
	if err != nil {
		return nil, fmt.Errorf("list workflow runs: %w", err)
	}
	var runs []alertRun
	if err := json.Unmarshal(raw, &runs); err != nil {
		return nil, fmt.Errorf("invalid workflow run list: %w", err)
	}
	return runs, nil
}

// readAlertClaims reads the dispatch claims for one repository. A missing
// ledger is an absent source, never an error.
func readAlertClaims(ctx context.Context, db, repo string) ([]DispatchClaim, error) {
	if strings.TrimSpace(db) == "" {
		return nil, nil
	}
	l, err := publicationLedger(db, false)
	if err != nil {
		return nil, nil
	}
	claims, err := l.DispatchClaims(ctx)
	l.Close()
	if err != nil {
		return nil, err
	}
	out := []DispatchClaim{}
	for _, c := range claims {
		if strings.EqualFold(c.Repo, repo) {
			out = append(out, c)
		}
	}
	return out, nil
}

// heartbeatPath is the sibling file the watcher writes after every
// successful poll. It is separate from the checkpoint so a quiet poll never
// rewrites job state and never wakes the dispatch path unit.
func heartbeatPath(statePath string) string {
	if strings.TrimSpace(statePath) == "" {
		return ""
	}
	ext := filepath.Ext(statePath)
	base := strings.TrimSuffix(statePath, ext)
	return base + ".heartbeat.json"
}

type heartbeat struct {
	Repo       string    `json:"repo"`
	ObservedAt time.Time `json:"observed_at"`
}

func writeHeartbeat(statePath, repo string, at time.Time) error {
	path := heartbeatPath(statePath)
	if path == "" {
		return fmt.Errorf("heartbeat needs a checkpoint path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pr-heartbeat-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(heartbeat{Repo: repo, ObservedAt: at.UTC()})
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func readHeartbeat(statePath string) (time.Time, bool, error) {
	path := heartbeatPath(statePath)
	if path == "" {
		return time.Time{}, false, fmt.Errorf("no checkpoint path configured")
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read watcher heartbeat: %w", err)
	}
	var h heartbeat
	if err := json.Unmarshal(raw, &h); err != nil {
		return time.Time{}, false, fmt.Errorf("decode watcher heartbeat: %w", err)
	}
	if h.ObservedAt.IsZero() {
		return time.Time{}, false, fmt.Errorf("watcher heartbeat has no observation time")
	}
	return h.ObservedAt.UTC(), true, nil
}

// requireExistingLedger refuses to create a ledger. Every VCTO writer shares
// one operator-owned file; a typo must not start a second one.
func requireExistingLedger(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("alerts require the existing private dispatch ledger")
	}
	return nil
}

// alertState is one durable incident record.
type alertState struct {
	Kind         string
	Subject      string
	FirstSeen    time.Time
	LastNotified time.Time
	Active       bool
	Notified     bool
}

// AlertStates returns the recorded incidents for a scope.
func (l *Ledger) AlertStates(ctx context.Context, scope Enrollment) (map[string]alertState, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT kind,subject,first_seen_ns,last_notified_ns,active,notified FROM alert_state WHERE scope=?`, scope.key())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]alertState{}
	for rows.Next() {
		var kind, subject string
		var firstNS, lastNS int64
		var active, notified int
		if err := rows.Scan(&kind, &subject, &firstNS, &lastNS, &active, &notified); err != nil {
			return nil, err
		}
		out[alertStateKey(kind, subject)] = alertState{
			Kind: kind, Subject: subject,
			FirstSeen:    time.Unix(0, firstNS).UTC(),
			LastNotified: time.Unix(0, lastNS).UTC(),
			Active:       active == 1, Notified: notified == 1,
		}
	}
	return out, rows.Err()
}

// RecordAlertState records one incident observation. It is written only by an
// apply pass and never by preview.
func (l *Ledger) RecordAlertState(ctx context.Context, scope Enrollment, kind, subject string, firstSeen, lastNotified time.Time, active, notified bool) error {
	if kind == "" || subject == "" {
		return fmt.Errorf("invalid alert state")
	}
	_, err := l.db.ExecContext(ctx, `INSERT INTO alert_state(scope,kind,subject,first_seen_ns,last_notified_ns,active,notified) VALUES (?,?,?,?,?,?,?)
ON CONFLICT(scope,kind,subject) DO UPDATE SET first_seen_ns=excluded.first_seen_ns,last_notified_ns=excluded.last_notified_ns,active=excluded.active,notified=excluded.notified`,
		scope.key(), kind, subject, firstSeen.UnixNano(), lastNotified.UnixNano(), boolInt(active), boolInt(notified))
	return err
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// readAlertStates reads the recorded incidents. A ledger that predates the
// alert table has no incidents yet; preview never migrates a ledger.
func readAlertStates(ctx context.Context, db string, scope Enrollment) (map[string]alertState, error) {
	if strings.TrimSpace(db) == "" {
		return map[string]alertState{}, nil
	}
	l, err := publicationLedger(db, false)
	if err != nil {
		return map[string]alertState{}, nil
	}
	states, err := l.AlertStates(ctx, scope)
	l.Close()
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return map[string]alertState{}, nil
		}
		return nil, err
	}
	return states, nil
}

// deliverAlerts sends the due alerts and records the incident state. A
// failed destination never duplicates a successful one.
func deliverAlerts(ctx context.Context, o AlertOptions, scope Enrollment, report AlertReport, states map[string]alertState) error {
	// The apply path owns the ledger: it migrates an existing file in place
	// and records the incident state. It never creates a new ledger.
	if err := requireExistingLedger(o.DB); err != nil {
		return err
	}
	l, err := OpenLedger(ctx, o.DB)
	if err != nil {
		return err
	}
	defer l.Close()
	now := report.Now
	poster := o.poster
	if poster == nil {
		poster = newAlertPoster(o)
	}
	for i := range report.Alerts {
		a := &report.Alerts[i]
		st := states[alertStateKey(a.Kind, a.Subject)]
		if a.Recovered {
			if err := l.RecordAlertState(ctx, scope, a.Kind, a.Subject, a.FirstSeen, st.LastNotified, false, st.Notified); err != nil {
				return err
			}
			a.State = "cleared"
			continue
		}
		if a.Baseline {
			// The first pass records what is already true. A one-shot
			// event is marked as already reported so it never fires
			// later; a condition keeps its incident open.
			notified := st.Notified
			if a.Event {
				notified = true
			}
			if err := l.RecordAlertState(ctx, scope, a.Kind, a.Subject, a.FirstSeen, st.LastNotified, true, notified); err != nil {
				return err
			}
			a.State = "baseline"
			continue
		}
		if !a.Due {
			lastNotified, notified := st.LastNotified, st.Notified
			if a.Recurrence {
				// A recurrence starts a fresh incident, so the old
				// receipt must not suppress its first notification.
				lastNotified, notified = time.Time{}, false
			}
			// Keep the notification receipt: a suppressed alert must not
			// reset the incident into an unnotified one.
			if err := l.RecordAlertState(ctx, scope, a.Kind, a.Subject, a.FirstSeen, lastNotified, true, notified); err != nil {
				return err
			}
			continue
		}
		text := alertMessage(a)
		for _, d := range o.Policy.Destinations {
			if _, err := poster.post(ctx, d, text); err != nil {
				a.State = "failed"
				a.Error = err.Error()
				continue
			}
			a.Delivered = append(a.Delivered, strings.ToLower(d.Kind)+":"+d.Target)
		}
		if len(a.Delivered) == 0 {
			if a.Error == "" {
				a.Error = "no destination accepted the alert"
			}
			a.State = "failed"
			if err := l.RecordAlertState(ctx, scope, a.Kind, a.Subject, a.FirstSeen, st.LastNotified, true, st.Notified); err != nil {
				return err
			}
			continue
		}
		a.State = "notified"
		if err := l.RecordAlertState(ctx, scope, a.Kind, a.Subject, a.FirstSeen, now, true, true); err != nil {
			return err
		}
	}
	// Mark the pass so the next one is not a baseline any more.
	if err := l.RecordAlertState(ctx, scope, alertKindBaseline, "alerts", report.Now, report.Now, false, true); err != nil {
		return err
	}
	return nil
}

func alertMessage(a *Alert) string {
	var b strings.Builder
	b.WriteString("Temper alert · ")
	b.WriteString(a.Kind)
	b.WriteString(" · ")
	b.WriteString(truncateAlert(a.Subject, alertMaxSubjectLength))
	if a.PR > 0 {
		b.WriteString(fmt.Sprintf(" (PR #%d)", a.PR))
	}
	if a.Detail != "" {
		b.WriteString(" — ")
		b.WriteString(truncateAlert(a.Detail, alertMaxDetailLength))
	}
	if a.Link != "" {
		b.WriteString(" — ")
		b.WriteString(a.Link)
	}
	return b.String()
}

func truncateAlert(s string, max int) string {
	s = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(s), "\r", " "), "\n", " ")
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// alertPoster delivers one alert message to one destination.
type alertPoster interface {
	post(ctx context.Context, destination AlertDestination, text string) (string, error)
}

func newAlertPoster(o AlertOptions) alertPoster {
	return alertPosterFunc(func(ctx context.Context, d AlertDestination, text string) (string, error) {
		switch strings.ToLower(d.Kind) {
		case "slack":
			if o.SlackToken == "" {
				return "", fmt.Errorf("a Slack token is required for a Slack destination")
			}
			poster := newSlackReviewPoster(o.SlackToken)
			receipt, err := poster(ctx, d.Target, text, "")
			if err != nil {
				return "", err
			}
			return receipt.Permalink, nil
		case "telegram":
			if o.TelegramToken == "" {
				return "", fmt.Errorf("a Telegram token is required for a Telegram destination")
			}
			return telegramPost(ctx, o.TelegramToken, d.Target, text)
		}
		return "", fmt.Errorf("unsupported alert destination kind")
	})
}

type alertPosterFunc func(ctx context.Context, d AlertDestination, text string) (string, error)

func (f alertPosterFunc) post(ctx context.Context, d AlertDestination, text string) (string, error) {
	return f(ctx, d, text)
}

var telegramChat = regexp.MustCompile(`^-?[0-9]{5,20}$`)

// telegramBase is the API root. Tests point it at a local server.
var telegramBase = "https://api.telegram.org"

type telegramResponse struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
	Result      struct {
		MessageID int64 `json:"message_id"`
		Chat      struct {
			ID int64 `json:"id"`
		} `json:"chat"`
	} `json:"result"`
}

// telegramPost sends one message and verifies the chat and message identity.
func telegramPost(ctx context.Context, token, chat, text string) (string, error) {
	if !telegramChat.MatchString(chat) {
		return "", fmt.Errorf("invalid Telegram chat ID")
	}
	endpoint := telegramBase + "/bot" + url.PathEscape(token) + "/sendMessage"
	body, err := json.Marshal(map[string]any{"chat_id": chat, "text": text, "disable_web_page_preview": true})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Telegram returned HTTP %d", resp.StatusCode)
	}
	var parsed telegramResponse
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return "", fmt.Errorf("invalid Telegram API response: %w", err)
	}
	if !parsed.OK {
		return "", fmt.Errorf("Telegram rejected request: %q", parsed.Description)
	}
	want, err := strconv.ParseInt(chat, 10, 64)
	if err != nil {
		return "", fmt.Errorf("invalid Telegram chat ID")
	}
	if parsed.Result.Chat.ID != want || parsed.Result.MessageID <= 0 {
		return "", fmt.Errorf("Telegram response did not match the requested chat")
	}
	return fmt.Sprintf("telegram:%d/%d", parsed.Result.Chat.ID, parsed.Result.MessageID), nil
}
