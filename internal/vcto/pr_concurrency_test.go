package vcto

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/prsandbox"
)

// TestPRDispatchConcurrency runs parallel fake workers under race detection:
// bounded repository and worker limits, per-PR serialization, atomic
// reservations across competing schedulers, fair oldest-first scheduling,
// uncertain-claim retention and pause handling — all with the default
// concurrency preserved at one.
func TestPRDispatchConcurrency(t *testing.T) {
	fx := newForegroundLaunchFixture(t, "omp", "spark", "omp", "omp", "spark/fixture")
	dir := t.TempDir()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(gitBin, append([]string{"-C", fx.dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("-c", "user.name=F", "-c", "user.email=f@t.test", "commit", "--allow-empty", "-q", "-m", "init")
	base := runGit("rev-parse", "HEAD")
	headA := base
	for _, msg := range []string{"a1", "a2"} {
		if err := os.WriteFile(filepath.Join(fx.dir, "target.txt"), []byte(msg+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit("add", "target.txt")
		runGit("-c", "user.name=F", "-c", "user.email=f@t.test", "commit", "-q", "-m", msg)
		headA = runGit("rev-parse", "HEAD")
	}
	runGit("checkout", "-q", base)
	headB := base
	for _, msg := range []string{"b1", "b2"} {
		if err := os.WriteFile(filepath.Join(fx.dir, "other.txt"), []byte(msg+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit("add", "other.txt")
		runGit("-c", "user.name=F", "-c", "user.email=f@t.test", "commit", "-q", "-m", msg)
		headB = runGit("rev-parse", "HEAD")
	}
	runGit("checkout", "-q", headA)
	t.Setenv("REAL_GIT", gitBin)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	file := func(name, data string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file("git", `#!/bin/sh
if [ "$3" = fetch ]; then exit 0; fi
exec "$REAL_GIT" "$@"
`)
	file("gh", `#!/bin/sh
[ "$1 $2" = 'api graphql' ] || exit 1
case "$*" in
  *number=3*) printf '%s\n' "$PR_FIXTURE_3" ;;
  *number=4*) printf '%s\n' "$PR_FIXTURE_4" ;;
  *) exit 1 ;;
esac
`)
	now := time.Now().UTC().Add(-2 * time.Second)
	t.Setenv("QUOTA_FIXTURE", `{"fetched_at":"`+now.Format(time.RFC3339)+`","providers":{"omp":{"windows":[{"used_percent":15,"reset_at":"`+now.Add(time.Hour).Format(time.RFC3339)+`"}]}}}`)
	file("hermes", `#!/bin/sh
if [ "$1 $2 $3 $4" = 'quota status --cached --json' ]; then
  printf '%s\n' "$QUOTA_FIXTURE"
else
  exit 1
fi
`)
	node := strings.TrimSuffix(strings.SplitN(strings.NewReplacer("acme/demo", "demo/api", strings.Repeat("a", 40), headA).Replace(activityFixture), `"nodes":[`, 2)[1], `]}}}}`)
	liveA := `{"data":{"repository":{"nameWithOwner":"demo/api","pullRequest":{"author":{"login":"dev"},"baseRefOid":"` + base + `","isCrossRepository":false,` + node[1:] + `}}}`
	liveB := strings.NewReplacer(`"number":3`, `"number":4`, headA, headB).Replace(liveA)
	t.Setenv("PR_FIXTURE_3", liveA)
	t.Setenv("PR_FIXTURE_4", liveB)
	inventory := file("workers.json", `{"workers":[{"id":"omp","identity":"independent","agent":"omp","provider":"spark","repos":["demo/api"],"roles":["review"],"hermes_quota_key":"omp","capacity":2,"health":"ready","observed_at":"`+now.Format(time.RFC3339)+`","valid_for_seconds":600}]}`)
	snapA := prSnapshot{State: "OPEN", Head: headA, Items: map[string]activityValue{"draft": {State: "false"}}}
	snapB := prSnapshot{State: "OPEN", Head: headB, Items: map[string]activityValue{"draft": {State: "false"}}}
	checkpoint := func(name string, jobs ...PRJob) string {
		t.Helper()
		data, err := json.Marshal(prCheckpoint{Version: 1, Repo: "demo/api", PRs: map[int]prSnapshot{3: snapA, 4: snapB}, Jobs: jobs})
		if err != nil {
			t.Fatal(err)
		}
		return file(name, string(data))
	}
	job := func(action string, number int, head string, observed time.Time) PRJob {
		t.Helper()
		j := PRJob{Action: action, Head: head, Number: number, ObservedAt: observed}
		if action == "incremental" {
			j.Previous = base
		}
		j.ID = j.key("demo/api")
		return j
	}
	// Fake review workers that track how many run at the same time.
	var inflight, maxSeen, launches atomic.Int32
	started := make(chan string, 16)
	probe := func(delay time.Duration, fail bool) prProbe {
		return func(context.Context, string, string) (prWorker, error) {
			return func(_ context.Context, workspace, goal string, job prsandbox.Job) error {
				n := inflight.Add(1)
				launches.Add(1)
				for {
					m := maxSeen.Load()
					if n <= m || maxSeen.CompareAndSwap(m, n) {
						break
					}
				}
				defer inflight.Add(-1)
				_, fields, _ := strings.Cut(goal, "Required report identity: ")
				var id reviewIdentity
				if json.Unmarshal([]byte(fields), &id) != nil || id.RunID == "" {
					return os.ErrInvalid
				}
				started <- strconv.Itoa(id.PR)
				if delay > 0 {
					time.Sleep(delay)
				}
				if fail {
					return os.ErrInvalid
				}
				out, err := json.Marshal(reviewReport{id, "no_findings", []reviewFinding{}})
				if err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(workspace, "temper-pr-report.json"), out, 0o600)
			}, nil
		}
	}
	older := now.Add(-2 * time.Second)
	newer := now.Add(-1 * time.Second)
	options := func(state, db string, max int, delay time.Duration, fail bool) PRDispatchOptions {
		t.Helper()
		return PRDispatchOptions{probe: probe(delay, fail), Config: config.Defaults(), Repo: "demo/api",
			State: state, Workers: inventory, Checkout: fx.dir, DB: db, Apply: true,
			Policy: PRPolicy{Repo: "demo/api", NotBefore: older, Routes: []string{"review", "incremental"},
				Builders: map[string]string{"dev": "worker"}, Models: map[string]string{"omp": "spark/fixture"}, MaxConcurrent: max}}
	}
	decode := func(out string) []prDecision {
		t.Helper()
		var ds []prDecision
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			var d prDecision
			if json.Unmarshal([]byte(line), &d) != nil {
				t.Fatalf("bad decision %q", line)
			}
			ds = append(ds, d)
		}
		return ds
	}
	dispatch := func(o PRDispatchOptions) ([]prDecision, error) {
		t.Helper()
		var b bytes.Buffer
		err := DispatchPRJobs(t.Context(), o, &b)
		return decode(b.String()), err
	}

	// Concurrent independent PR jobs within the configured limits. The 2s
	// worker window must comfortably exceed second-launch latency (git
	// worktree setup in launchDispatch) on a loaded machine; at 150ms the
	// overlap assertion failed on unmodified code (verified by bisect).
	stateBoth := checkpoint("state.json", job("review", 3, headA, older), job("review", 4, headB, newer))
	ds, err := dispatch(options(stateBoth, filepath.Join(dir, "led-c.db"), 2, 2*time.Second, false))
	if err != nil || len(ds) != 2 || ds[0].State != "completed" || ds[1].State != "completed" || ds[0].Number != 3 || ds[1].Number != 4 {
		t.Fatalf("concurrent pass: %+v %v", ds, err)
	}
	if maxSeen.Load() != 2 {
		t.Fatalf("jobs did not overlap: max %d", maxSeen.Load())
	}
	// Replay (restart): everything is already reserved, nothing relaunches.
	if replay, err := dispatch(options(stateBoth, filepath.Join(dir, "led-c.db"), 2, 0, false)); err != nil ||
		replay[0].State != "already_reserved" || replay[1].State != "already_reserved" {
		t.Fatalf("replay relaunched: %+v %v", replay, err)
	}

	// Default of one: the second job waits its turn instead of overlapping.
	maxSeen.Store(0)
	stateDefault := checkpoint("state-d.json", job("review", 3, headA, older), job("review", 4, headB, newer))
	ds, err = dispatch(options(stateDefault, filepath.Join(dir, "led-d.db"), 0, 100*time.Millisecond, false))
	if err != nil || ds[0].State != "completed" || ds[1].State != "capacity_limited" || maxSeen.Load() != 1 {
		t.Fatalf("default one not enforced: %+v max=%d %v", ds, maxSeen.Load(), err)
	}
	// Fairness: the waiting job runs on the next pass, not the finished one.
	ds, err = dispatch(options(stateDefault, filepath.Join(dir, "led-d.db"), 0, 0, false))
	if err != nil || ds[0].State != "already_reserved" || ds[1].State != "completed" {
		t.Fatalf("starved job never ran: %+v %v", ds, err)
	}

	// An ineligible oldest job must not consume the pass capacity and starve
	// an eligible job behind it.
	t.Setenv("PR_FIXTURE_3", strings.Replace(liveA, `"author":{"login":"dev"}`, `"author":{"login":"kyle-aquino"}`, 1))
	maxSeen.Store(0)
	stateStarve := checkpoint("state-starve.json", job("review", 3, headA, older), job("review", 4, headB, newer))
	ds, err = dispatch(options(stateStarve, filepath.Join(dir, "led-starve.db"), 1, 0, false))
	if err != nil || len(ds) != 2 || ds[0].State != "author_not_enrolled" || ds[1].State != "completed" || maxSeen.Load() != 1 {
		t.Fatalf("ineligible oldest job starved eligible job: %+v max=%d %v", ds, maxSeen.Load(), err)
	}
	t.Setenv("PR_FIXTURE_3", liveA)

	// With no baseline the delta and explicit full review share one key.
	full := job("review", 3, headA, older)
	delta := job("incremental", 3, headA, newer)
	stateBothRoutes := checkpoint("state-both.json", delta, full)
	ds, err = dispatch(options(stateBothRoutes, filepath.Join(dir, "led-both.db"), 2, 0, false))
	if err != nil || len(ds) != 1 || ds[0].Job != full.ID || ds[0].State != "completed" {
		t.Fatalf("duplicate full review: %+v %v", ds, err)
	}

	// Exercise serialization with two distinct eligible deltas; a full
	// review and an uncovered delta now coalesce before reaching the lock.
	other := job("incremental", 3, headA, older)
	other.Previous = runGit("rev-parse", headA+"^")
	other.ID = other.key("demo/api")
	stateSerial := checkpoint("state-s.json", other, delta)
	serialOpts := options(stateSerial, filepath.Join(dir, "led-s.db"), 2, 100*time.Millisecond, false)
	serialOpts.Policy.Routes = []string{"incremental"}
	ds, err = dispatch(serialOpts)
	if err != nil || len(ds) != 2 {
		t.Fatalf("same-PR pass: %+v %v", ds, err)
	}
	completed := 0
	for _, d := range ds {
		switch d.State {
		case "completed":
			completed++
		case "capacity_limited":
			if !strings.Contains(d.Reason, "already running for this pull request") {
				t.Fatalf("wrong refusal: %+v", d)
			}
		default:
			t.Fatalf("same-PR jobs not serialized: %+v", d)
		}
	}
	if completed != 1 {
		t.Fatalf("want exactly one same-PR job running, got %d", completed)
	}

	// Competing schedulers on one shared ledger: duplicate jobs launch once,
	// and combined active work never exceeds the limit.
	stateRace := checkpoint("state-r.json", job("review", 3, headA, older), job("review", 4, headB, newer))
	raceDB := filepath.Join(dir, "led-r.db")
	if l, err := OpenLedger(context.Background(), raceDB); err != nil {
		t.Fatal(err)
	} else {
		l.Close()
	}
	raceBefore := launches.Load()
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var b bytes.Buffer
			o := options(stateRace, raceDB, 2, 120*time.Millisecond, false)
			if err := DispatchPRJobs(t.Context(), o, &b); err != nil {
				t.Errorf("competing scheduler %d: %v out=%s", i, err, b.String())
			}
		}(i)
	}
	wg.Wait()
	if extra := launches.Load() - raceBefore; extra != 2 {
		t.Fatalf("competing schedulers launched %d jobs, want exactly 2", extra)
	}

	// Confirmed terminal failures release their claims: an isolated worker
	// failure is verified, released, and the PR slot frees for new work.
	stateFail := checkpoint("state-f.json", delta)
	failDB := filepath.Join(dir, "led-f.db")
	failOpts := options(stateFail, failDB, 1, 0, true)
	failOpts.Policy.Routes = []string{"incremental"}
	ds, err = dispatch(failOpts)
	if err != nil || len(ds) != 1 || ds[0].State != "failed" || !strings.Contains(ds[0].Reason, "dispatch claim released") {
		t.Fatalf("failed worker not released cleanly: %+v %v", ds, err)
	}
	// Once full review is allowed, the failed delta has no admission
	// and the same checkpoint can use the freed slot for recovery.
	ds, err = dispatch(options(stateFail, failDB, 1, 0, false))
	if err != nil || len(ds) != 1 || ds[0].Job != full.ID || ds[0].State != "completed" {
		t.Fatalf("released slot not reusable: %+v %v", ds, err)
	}
	// Uncertain claims retain their capacity: a held serial row blocks new
	// work for that PR until an operator reconciles it.
	holdDB := filepath.Join(dir, "led-h.db")
	if l, err := OpenLedger(context.Background(), holdDB); err != nil {
		t.Fatal(err)
	} else {
		if acquired, _, err := l.ReservePRSerial(context.Background(), "demo/api", 3, 1, "omp", "pr-held", time.Now(), time.Now().Add(time.Hour)); err != nil || !acquired {
			t.Fatalf("manual hold: %v %v", acquired, err)
		}
		l.Close()
	}
	ds, err = dispatch(options(checkpoint("state-h.json", job("review", 3, headA, older)), holdDB, 1, 0, false))
	if err != nil || len(ds) != 1 || ds[0].State != "capacity_limited" ||
		(!strings.Contains(ds[0].Reason, "already running for this pull request") && !strings.Contains(ds[0].Reason, "concurrency limit")) {
		t.Fatalf("held serial row not retained: %+v %v", ds, err)
	}
	if l, err := OpenLedger(context.Background(), holdDB); err != nil {
		t.Fatal(err)
	} else {
		if ok, err := l.ReleasePRSerial(context.Background(), "demo/api", 3, "omp", "completed:reconciled"); err != nil || !ok {
			t.Fatalf("reconcile release: %v %v", ok, err)
		}
		l.Close()
	}
	ds, err = dispatch(options(checkpoint("state-h.json", job("review", 3, headA, older)), holdDB, 1, 0, false))
	if err != nil || len(ds) != 1 || ds[0].State != "completed" {
		t.Fatalf("reconciled slot not reusable: %+v %v", ds, err)
	}

	// Pause while busy: a repository pause set while a worker runs queues new
	// work for the other PR without touching the running job.
	for len(started) > 0 {
		<-started
	}
	pauseDB := filepath.Join(dir, "led-p.db")
	if l, err := OpenLedger(context.Background(), pauseDB); err != nil {
		t.Fatal(err)
	} else {
		l.Close()
	}
	slowDone := make(chan error, 1)
	go func() {
		ds, err := dispatch(options(checkpoint("state-p1.json", job("review", 3, headA, older)), pauseDB, 1, 400*time.Millisecond, false))
		if err != nil || len(ds) != 1 || ds[0].State != "completed" {
			slowDone <- fmt.Errorf("running job disturbed: %+v %v", ds, err)
			return
		}
		slowDone <- nil
	}()
	if n := <-started; n != "3" {
		t.Fatalf("expected PR 3 to start, got %s", n)
	}
	// A concurrent dispatch of an uncovered delta sees the active full
	// review's claim, even with room for another worker.
	ds, err = dispatch(options(checkpoint("active.json", delta), pauseDB, 2, 0, false))
	if err != nil || len(ds) != 1 || ds[0].Job != full.ID || ds[0].State != "already_reserved" || ds[0].Launch != nil {
		t.Fatalf("active review duplicated: %+v %v", ds, err)
	}
	if l, err := OpenLedger(context.Background(), pauseDB); err != nil {
		t.Fatal(err)
	} else {
		if _, err := l.SetPause(context.Background(), &Pause{Scope: PauseScopeRepository, Target: "demo/api", Reason: "operator hold", Until: time.Now().Add(time.Hour)}, time.Now()); err != nil {
			t.Fatal(err)
		}
		l.Close()
	}
	ds, err = dispatch(options(checkpoint("state-p2.json", job("review", 4, headB, newer)), pauseDB, 2, 0, false))
	if err != nil || len(ds) != 1 || ds[0].State != "queued" || ds[0].Decision.Selected != nil {
		t.Fatalf("pause while busy not honored: %+v %v", ds, err)
	}
	if err := <-slowDone; err != nil {
		t.Fatal(err)
	}

	// Per-route caps layer under the global cap: with global room for 4,
	// review admits 1 and classify admits 0 in the same concurrent pass.
	maxSeen.Store(0)
	routeBefore := launches.Load()
	classify := job("classify", 4, headB, now)
	classify.Sources = map[string]activityValue{"draft": {State: "false"}}
	classify.ID = classify.key("demo/api")
	stateRoutes := checkpoint("state-routes.json", job("review", 3, headA, older), job("review", 4, headB, newer), classify)
	routeOpts := options(stateRoutes, filepath.Join(dir, "led-routes.db"), 4, 150*time.Millisecond, false)
	routeOpts.Policy.Routes = []string{"review", "classify"}
	routeOpts.Policy.MaxConcurrentByRoute = map[string]int{"review": 1, "classify": 0}
	ds, err = dispatch(routeOpts)
	if err != nil || len(ds) != 3 {
		t.Fatalf("route-cap pass: %+v %v", ds, err)
	}
	if ds[0].Action != "review" || ds[0].State != "completed" ||
		ds[1].Action != "review" || ds[1].State != "capacity_limited" || !strings.Contains(ds[1].Reason, "route concurrency limit reached") ||
		ds[2].Action != "classify" || ds[2].State != "capacity_limited" || !strings.Contains(ds[2].Reason, "route concurrency limit reached") {
		t.Fatalf("per-route caps not enforced independently: %+v", ds)
	}
	if maxSeen.Load() != 1 || launches.Load()-routeBefore != 1 {
		t.Fatalf("route caps leaked launches: max=%d launches=%d", maxSeen.Load(), launches.Load()-routeBefore)
	}
}
