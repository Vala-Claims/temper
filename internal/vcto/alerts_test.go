package vcto

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func alertFixtureLedger(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vcto.db")
	l, err := OpenLedger(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	return path
}

func alertPolicy(repo string) *AlertPolicy {
	return &AlertPolicy{
		Repo: repo,
		Destinations: []AlertDestination{
			{Kind: "slack", Target: "C0123456789"},
			{Kind: "telegram", Target: "-1001234567890"},
		},
	}
}

func alertRunner(t *testing.T, prs string, runs string) ghRunner {
	t.Helper()
	return func(_ context.Context, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(joined, "pr list"):
			return []byte(prs), nil
		case strings.HasPrefix(joined, "run list"):
			return []byte(runs), nil
		}
		t.Fatalf("unexpected gh args: %v", args)
		return nil, nil
	}
}

func TestAlertPolicyValidation(t *testing.T) {
	repo := "demo/api"
	valid := alertPolicy(repo)
	if err := valid.validate(repo, true); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
	// A preview may run before a destination is named.
	preview := &AlertPolicy{Repo: repo}
	if err := preview.validate(repo, false); err != nil {
		t.Fatalf("preview policy rejected: %v", err)
	}
	if err := preview.validate(repo, true); err == nil {
		t.Fatal("delivery without a destination accepted")
	}
	wrong := alertPolicy("demo/other")
	if err := wrong.validate(repo, true); err == nil {
		t.Fatal("policy for another repository accepted")
	}
	none := &AlertPolicy{Repo: repo}
	if err := none.validate(repo, true); err == nil {
		t.Fatal("policy without destinations accepted")
	}
	badChannel := &AlertPolicy{Repo: repo, Destinations: []AlertDestination{{Kind: "slack", Target: "not-a-channel"}}}
	if err := badChannel.validate(repo, true); err == nil {
		t.Fatal("invalid Slack channel accepted")
	}
	badChat := &AlertPolicy{Repo: repo, Destinations: []AlertDestination{{Kind: "telegram", Target: "abc"}}}
	if err := badChat.validate(repo, true); err == nil {
		t.Fatal("invalid Telegram chat accepted")
	}
	unknown := &AlertPolicy{Repo: repo, Destinations: []AlertDestination{{Kind: "email", Target: "a@b.test"}}}
	if err := unknown.validate(repo, true); err == nil {
		t.Fatal("unknown destination kind accepted")
	}
	dup := &AlertPolicy{Repo: repo, Destinations: []AlertDestination{
		{Kind: "slack", Target: "C0123456789"}, {Kind: "slack", Target: "C0123456789"}}}
	if err := dup.validate(repo, true); err == nil {
		t.Fatal("duplicate destination accepted")
	}
}

func TestBuildAlertConditions(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	policy := alertPolicy("demo/api")
	in := alertInputs{
		PRs: []alertPR{
			{Number: 3, Head: testHead, MergeStateStatus: "BLOCKED", Checks: []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			}{{Name: "test", Status: "completed", Conclusion: "failure"}}},
			{Number: 4, Head: testHead, ReviewDecision: "CHANGES_REQUESTED"},
			{Number: 5, Head: testHead, IsDraft: true, MergeStateStatus: "BLOCKED"},
			{Number: 6, Head: testHead, MergeStateStatus: "CLEAN"},
		},
		Claims: []DispatchClaim{
			{Job: "pr-held", Held: true, LeaseUntil: now.Add(-time.Minute)},
			{Job: "pr-old", Held: true, LeaseUntil: now.Add(time.Hour), HeldSince: now.Add(-45 * time.Minute), HeldSinceKnown: true},
			{Job: "pr-fresh", Held: true, LeaseUntil: now.Add(time.Hour), HeldSince: now.Add(-time.Minute), HeldSinceKnown: true},
			{Job: "pr-failed", Outcome: "failed: worker exit status 1", FinishedAt: now.Add(-time.Minute), FinishedAtKnown: true},
			{Job: "pr-old-failure", Outcome: "failed: worker exit status 1", FinishedAt: now.Add(-72 * time.Hour), FinishedAtKnown: true},
			{Job: "pr-unknown-failure", Outcome: "failed: worker exit status 1"},
			{Job: "pr-ok", Outcome: "completed"},
		},
		Deploys: []alertRun{
			{ID: 10, WorkflowName: "Deploy to GCP", Conclusion: "failure", URL: "https://github.com/demo/api/actions/runs/10",
				CreatedAt: now.Add(-time.Minute).Format(time.RFC3339)},
			{ID: 11, WorkflowName: "Deploy to GCP", Conclusion: "success"},
			{ID: 12, WorkflowName: "Test", Conclusion: "failure"},
			{ID: 13, WorkflowName: "Deploy to GCP", Conclusion: "failure",
				CreatedAt: now.Add(-72 * time.Hour).Format(time.RFC3339)},
			{ID: 14, WorkflowName: "Deploy to GCP", Conclusion: "failure"},
		},
		HeartbeatPresent: true,
		HeartbeatAt:      now.Add(-30 * time.Minute),
	}
	conditions := buildAlertConditions(now, policy, in)
	kinds := map[string]string{}
	for _, c := range conditions {
		kinds[c.Kind+"|"+c.Subject] = c.Detail
	}
	for _, want := range []string{
		alertKindBlocked + "|pr#3",
		alertKindStaleChange + "|pr#4",
		alertKindStuckClaim + "|claim:pr-held",
		alertKindStuckClaim + "|claim:pr-old",
		alertKindWorkerFailure + "|claim:pr-failed",
		alertKindDeployFailure + "|run:10",
		alertKindScanStalled + "|watcher",
	} {
		if _, ok := kinds[want]; !ok {
			t.Fatalf("missing condition %s: %+v", want, kinds)
		}
	}
	for _, absent := range []string{
		alertKindBlocked + "|pr#5",
		alertKindBlocked + "|pr#6",
		alertKindStaleChange + "|pr#5",
		alertKindStuckClaim + "|claim:pr-fresh",
		alertKindWorkerFailure + "|claim:pr-ok",
		alertKindWorkerFailure + "|claim:pr-old-failure",
		alertKindWorkerFailure + "|claim:pr-unknown-failure",
		alertKindDeployFailure + "|run:11",
		alertKindDeployFailure + "|run:12",
		alertKindDeployFailure + "|run:13",
		alertKindDeployFailure + "|run:14",
	} {
		if _, ok := kinds[absent]; ok {
			t.Fatalf("unexpected condition %s", absent)
		}
	}
	if detail := kinds[alertKindBlocked+"|pr#3"]; detail != "1 failing checks" {
		t.Fatalf("unexpected blocker detail: %q", detail)
	}
}

func TestAlertThresholdAndDedupe(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	policy := alertPolicy("demo/api")
	policy.BlockedAfterSeconds = 1800
	blocked := []alertPR{{Number: 3, Head: testHead, MergeStateStatus: "BLOCKED", Checks: []struct {
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	}{{Name: "test", Status: "completed", Conclusion: "failure"}}}}
	inputs := alertInputs{PRs: blocked, HeartbeatPresent: true, HeartbeatAt: now}
	conditions := buildAlertConditions(now, policy, inputs)
	if len(conditions) != 1 || conditions[0].Threshold != 30*time.Minute {
		t.Fatalf("unexpected conditions: %+v", conditions)
	}
	// The detector itself never sees a clock for the incident: the first
	// observation time comes from the ledger.
	if !conditions[0].FirstSeen.IsZero() {
		t.Fatal("the detector must not invent a first-seen time")
	}
	if !hasCondition(conditions, alertStateKey(alertKindBlocked, "pr#3")) {
		t.Fatal("condition key mismatch")
	}
	// A recorded incident that is 40 minutes old is past the 30-minute
	// threshold; one recorded 10 minutes ago is not.
	for _, age := range []time.Duration{40 * time.Minute, 10 * time.Minute} {
		first := now.Add(-age)
		due := now.Sub(first) >= conditions[0].Threshold
		if due != (age >= 30*time.Minute) {
			t.Fatalf("threshold at %s: due=%v", age, due)
		}
	}
}

func TestDetectAlertsPreviewIsReadOnly(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	db := alertFixtureLedger(t)
	state := filepath.Join(t.TempDir(), "pr-watch.json")
	if err := writeHeartbeat(state, "demo/api", now); err != nil {
		t.Fatal(err)
	}
	prs := `[{"number":3,"headRefOid":"` + testHead + `","mergeStateStatus":"BLOCKED","statusCheckRollup":[{"name":"test","status":"completed","conclusion":"failure"}]}]`
	report, err := DetectAlerts(t.Context(), AlertOptions{
		Repo: "demo/api", DB: db, State: state, Policy: alertPolicy("demo/api"), Now: now,
		run: alertRunner(t, prs, `[]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Mode != "preview" || len(report.Alerts) != 1 || report.Alerts[0].Kind != alertKindBlocked {
		t.Fatalf("unexpected report: %+v", report)
	}
	if report.Alerts[0].Due {
		t.Fatal("a first observation must not be due")
	}
	// Preview must not have written any incident state.
	states, err := readAlertStates(t.Context(), db, mustScope(t, "demo/api"))
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 0 {
		t.Fatalf("preview wrote incident state: %+v", states)
	}
}

func mustScope(t *testing.T, repo string) Enrollment {
	t.Helper()
	scope, err := Enroll([]string{repo}, []string{"alerts"})
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

type recordingPoster struct {
	mu      sync.Mutex
	sent    []string
	failFor map[string]bool
}

func (p *recordingPoster) post(_ context.Context, d AlertDestination, text string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := strings.ToLower(d.Kind) + ":" + d.Target
	if p.failFor[key] {
		return "", context.DeadlineExceeded
	}
	p.sent = append(p.sent, key+"|"+text)
	return key, nil
}

func TestDetectAlertsApplyNotifiesOnceAndRecovers(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	db := alertFixtureLedger(t)
	state := filepath.Join(t.TempDir(), "pr-watch.json")
	if err := writeHeartbeat(state, "demo/api", now); err != nil {
		t.Fatal(err)
	}
	prs := `[{"number":3,"headRefOid":"` + testHead + `","mergeStateStatus":"BLOCKED","statusCheckRollup":[{"name":"test","status":"completed","conclusion":"failure"}]}]`
	poster := &recordingPoster{failFor: map[string]bool{}}
	opts := AlertOptions{
		Repo: "demo/api", DB: db, State: state, Policy: alertPolicy("demo/api"), Apply: true,
		SlackToken: "fixture", Now: now, run: alertRunner(t, prs, `[]`), poster: poster,
	}
	report, err := DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != 0 {
		t.Fatalf("a first observation must not notify: %v", poster.sent)
	}
	// Age the incident past the threshold. The watcher keeps reporting.
	if err := writeHeartbeat(state, "demo/api", now.Add(40*time.Minute)); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(40 * time.Minute)
	report, err = DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != 2 || report.Alerts[0].State != "notified" || len(report.Alerts[0].Delivered) != 2 {
		t.Fatalf("expected two deliveries: %+v %v", report.Alerts, poster.sent)
	}
	if !strings.Contains(poster.sent[0], "PR #3") || !strings.Contains(poster.sent[0], "1 failing checks") {
		t.Fatalf("unexpected message: %v", poster.sent)
	}
	// The next pass inside the repeat window must stay quiet.
	if err := writeHeartbeat(state, "demo/api", now.Add(50*time.Minute)); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(50 * time.Minute)
	before := len(poster.sent)
	report, err = DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != before || report.Alerts[0].Due {
		t.Fatalf("repeat window ignored: %+v %v", report.Alerts, poster.sent)
	}
	// A recovery clears the incident.
	if err := writeHeartbeat(state, "demo/api", now.Add(60*time.Minute)); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(60 * time.Minute)
	opts.run = alertRunner(t, `[]`, `[]`)
	report, err = DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	cleared := false
	for _, a := range report.Alerts {
		if a.Recovered && a.Kind == alertKindBlocked {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("recovery not reported: %+v", report.Alerts)
	}
	// A recurrence after the recovery ages from the new observation, so a
	// flapping condition cannot re-notify immediately.
	if err := writeHeartbeat(state, "demo/api", now.Add(100*time.Minute)); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(100 * time.Minute)
	opts.run = alertRunner(t, prs, `[]`)
	before = len(poster.sent)
	report, err = DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != before || report.Alerts[0].Due {
		t.Fatalf("recurrence notified before the threshold: %+v %v", report.Alerts, poster.sent)
	}
	// Once the recurrence passes the threshold it notifies again.
	if err := writeHeartbeat(state, "demo/api", now.Add(140*time.Minute)); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(140 * time.Minute)
	report, err = DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != before+2 || report.Alerts[0].State != "notified" {
		t.Fatalf("recurrence did not notify: %+v %v", report.Alerts, poster.sent)
	}
}

func TestDetectAlertsPartialDelivery(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	db := alertFixtureLedger(t)
	state := filepath.Join(t.TempDir(), "pr-watch.json")
	if err := writeHeartbeat(state, "demo/api", now); err != nil {
		t.Fatal(err)
	}
	runs := `[{"databaseId":10,"workflowName":"Deploy to GCP","status":"completed","conclusion":"failure","url":"https://github.com/demo/api/actions/runs/10","createdAt":"` + now.Add(-time.Minute).Format(time.RFC3339) + `"}]`
	poster := &recordingPoster{failFor: map[string]bool{"slack:C0123456789": true}}
	opts := AlertOptions{
		Repo: "demo/api", DB: db, State: state, Policy: alertPolicy("demo/api"), Apply: true,
		SlackToken: "fixture", TelegramToken: "fixture", Now: now,
		run: alertRunner(t, `[]`, runs), poster: poster,
	}
	// The first pass is a baseline; the failure appears afterwards.
	if _, err := DetectAlerts(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	if err := writeHeartbeat(state, "demo/api", now); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(time.Minute)
	opts.run = alertRunner(t, `[]`, `[{"databaseId":11,"workflowName":"Deploy to GCP","status":"completed","conclusion":"failure","url":"https://github.com/demo/api/actions/runs/11","createdAt":"`+now.Format(time.RFC3339)+`"}]`)
	report, err := DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != 1 || !strings.HasPrefix(poster.sent[0], "telegram:") {
		t.Fatalf("unexpected deliveries: %v", poster.sent)
	}
	var deploy *Alert
	for i := range report.Alerts {
		if report.Alerts[i].Kind == alertKindDeployFailure {
			deploy = &report.Alerts[i]
		}
	}
	if deploy == nil || deploy.State != "notified" || len(deploy.Delivered) != 1 {
		t.Fatalf("unexpected deployment alert: %+v", deploy)
	}
	if deploy.Link != "https://github.com/demo/api/actions/runs/11" {
		t.Fatalf("missing run link: %+v", deploy)
	}
}

func TestDetectAlertsIsolatesRepositories(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	db := alertFixtureLedger(t)
	state := filepath.Join(t.TempDir(), "pr-watch.json")
	if err := writeHeartbeat(state, "demo/other", now); err != nil {
		t.Fatal(err)
	}
	prs := `[{"number":3,"headRefOid":"` + testHead + `","mergeStateStatus":"BLOCKED","statusCheckRollup":[{"name":"test","status":"completed","conclusion":"failure"}]}]`
	report, err := DetectAlerts(t.Context(), AlertOptions{
		Repo: "demo/api", DB: db, State: state, Policy: alertPolicy("demo/api"), Now: now,
		run: alertRunner(t, prs, `[]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Alerts) != 1 || report.Alerts[0].Kind != alertKindBlocked {
		t.Fatalf("unexpected alerts: %+v", report.Alerts)
	}
	// The same condition under another repository is a separate incident.
	scope := mustScope(t, "demo/other")
	states, err := readAlertStates(t.Context(), db, scope)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 0 {
		t.Fatalf("cross-repository state leak: %+v", states)
	}
}

func TestTelegramPostVerifiesChat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botfixture/sendMessage" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("invalid payload: %v", err)
		}
		if payload["chat_id"] != "-1001234567890" {
			t.Errorf("unexpected chat: %v", payload["chat_id"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":9,"chat":{"id":-1001234567890}}}`))
	}))
	defer server.Close()
	old := telegramBase
	telegramBase = server.URL
	defer func() { telegramBase = old }()
	got, err := telegramPost(t.Context(), "fixture", "-1001234567890", "alert")
	if err != nil || got != "telegram:-1001234567890/9" {
		t.Fatalf("telegram post: %q %v", got, err)
	}
	if _, err := telegramPost(t.Context(), "fixture", "not-a-chat", "alert"); err == nil {
		t.Fatal("invalid chat accepted")
	}
}

func TestTelegramPostRejectsWrongChat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":9,"chat":{"id":-1009999999999}}}`))
	}))
	defer server.Close()
	old := telegramBase
	telegramBase = server.URL
	defer func() { telegramBase = old }()
	if _, err := telegramPost(t.Context(), "fixture", "-1001234567890", "alert"); err == nil {
		t.Fatal("mismatched chat accepted")
	}
}

func TestWatchHeartbeatRecordsQuietPolls(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "pr-watch.json")
	if _, present, err := readHeartbeat(state); err != nil || present {
		t.Fatalf("unexpected heartbeat: %v %v", present, err)
	}
	at := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	if err := writeHeartbeat(state, "demo/api", at); err != nil {
		t.Fatal(err)
	}
	got, present, err := readHeartbeat(state)
	if err != nil || !present || !got.Equal(at) {
		t.Fatalf("heartbeat: %v %v %v", got, present, err)
	}
	if filepath.Base(heartbeatPath(state)) != "pr-watch.heartbeat.json" {
		t.Fatalf("unexpected heartbeat path: %s", heartbeatPath(state))
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("heartbeat wrote the checkpoint")
	}
}

func TestAlertMessageOmitsUntrustedText(t *testing.T) {
	a := Alert{Kind: alertKindBlocked, Subject: "pr#3", PR: 3,
		Detail: "1 failing checks", Link: "https://github.com/demo/api/pull/3"}
	text := alertMessage(&a)
	if !strings.Contains(text, "merge_blocked") || !strings.Contains(text, "PR #3") {
		t.Fatalf("unexpected message: %q", text)
	}
	if strings.Contains(text, "\n") {
		t.Fatalf("message contains a newline: %q", text)
	}
	long := Alert{Kind: alertKindBlocked, Subject: strings.Repeat("x", 500), Detail: strings.Repeat("y", 900)}
	if len(alertMessage(&long)) > 1024 {
		t.Fatalf("message not truncated: %d", len(alertMessage(&long)))
	}
}

func TestDetectAlertsBaselinesExistingEvents(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	db := alertFixtureLedger(t)
	state := filepath.Join(t.TempDir(), "pr-watch.json")
	if err := writeHeartbeat(state, "demo/api", now); err != nil {
		t.Fatal(err)
	}
	runs := `[{"databaseId":10,"workflowName":"Deploy to GCP","status":"completed","conclusion":"failure","url":"https://github.com/demo/api/actions/runs/10","createdAt":"` + now.Add(-time.Minute).Format(time.RFC3339) + `"}]`
	poster := &recordingPoster{failFor: map[string]bool{}}
	opts := AlertOptions{
		Repo: "demo/api", DB: db, State: state, Policy: alertPolicy("demo/api"), Apply: true,
		SlackToken: "fixture", Now: now, run: alertRunner(t, `[]`, runs), poster: poster,
	}
	report, err := DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != 0 {
		t.Fatalf("the first pass replayed history: %v", poster.sent)
	}
	for _, a := range report.Alerts {
		if a.Kind == alertKindDeployFailure && a.State != "baseline" {
			t.Fatalf("existing failure not baselined: %+v", a)
		}
	}
	// The same failure never fires later.
	if err := writeHeartbeat(state, "demo/api", now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(10 * time.Minute)
	report, err = DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != 0 {
		t.Fatalf("a baselined failure fired later: %v", poster.sent)
	}
	for _, a := range report.Alerts {
		if a.Kind == alertKindDeployFailure && a.State != "notified" {
			t.Fatalf("baselined failure changed state: %+v", a)
		}
	}
	// A new failure after the baseline fires once.
	if err := writeHeartbeat(state, "demo/api", now.Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(20 * time.Minute)
	opts.run = alertRunner(t, `[]`, `[{"databaseId":11,"workflowName":"Deploy to GCP","status":"completed","conclusion":"failure","url":"https://github.com/demo/api/actions/runs/11","createdAt":"`+now.Add(19*time.Minute).Format(time.RFC3339)+`"}]`)
	report, err = DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != 2 || report.Alerts[0].State != "notified" {
		t.Fatalf("a new failure did not fire: %+v %v", report.Alerts, poster.sent)
	}
	// The next pass does not repeat it.
	if err := writeHeartbeat(state, "demo/api", now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(30 * time.Minute)
	before := len(poster.sent)
	report, err = DetectAlerts(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(poster.sent) != before {
		t.Fatalf("a one-shot failure repeated: %+v %v", report.Alerts, poster.sent)
	}
}

func TestDetectAlertsIgnoresStaleFailures(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC)
	policy := alertPolicy("demo/api")
	claims := []DispatchClaim{
		{Job: "pr-old", Outcome: "failed: run", FinishedAt: now.Add(-72 * time.Hour), FinishedAtKnown: true},
		{Job: "pr-unknown", Outcome: "failed: run"},
		{Job: "pr-fresh", Outcome: "failed: run", FinishedAt: now.Add(-time.Minute), FinishedAtKnown: true},
	}
	conditions := buildAlertConditions(now, policy, alertInputs{Claims: claims, HeartbeatPresent: true, HeartbeatAt: now})
	found := map[string]bool{}
	for _, c := range conditions {
		if c.Kind == alertKindWorkerFailure {
			found[c.Subject] = true
		}
	}
	if len(found) != 1 || !found["claim:pr-fresh"] {
		t.Fatalf("stale failures were not filtered: %+v", found)
	}
}

// TestDispatchClaimsToleratesUnmigratedLedger proves a read-only consumer
// can read a ledger that predates the outcome timestamp column.
func TestDispatchClaimsToleratesUnmigratedLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vcto.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE action_journal (scope TEXT NOT NULL, action_key TEXT NOT NULL, owner TEXT NOT NULL, lease_until_ns INTEGER NOT NULL, outcome TEXT NOT NULL DEFAULT '', created_ns INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (scope,action_key));
PRAGMA user_version=5;`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO action_journal(scope,action_key,owner,lease_until_ns,outcome,created_ns) VALUES (?,?,?,?,?,?)`,
		"vcto-dispatch", "demo/api\x00review\x00job-1", "omp", 1, "failed:run", 7); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	l, err := publicationLedger(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	claims, err := l.DispatchClaims(t.Context())
	if err != nil {
		t.Fatalf("unmigrated ledger unreadable: %v", err)
	}
	if len(claims) != 1 || claims[0].Job != "job-1" || claims[0].Outcome != "failed:run" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if claims[0].FinishedAtKnown || !claims[0].FinishedAt.IsZero() {
		t.Fatalf("unknown finish time invented: %+v", claims[0])
	}
}
