package vcto

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReadSnapshot(t *testing.T) {
	f, err := os.Open("testdata/factory.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	got, err := ReadSnapshot(f, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.CompletedLast24h != 1 || len(got.OpenPRs) != 2 || len(got.InReview) != 1 || len(got.InProgress) != 1 {
		t.Fatalf("unexpected projection: %+v", got)
	}
	if got.InProgress[0].ID != "ticket-reopened" || got.OpenPRs[0].Repo != "demo/api" || got.OpenPRs[0].Number != got.OpenPRs[1].Number {
		t.Fatalf("wrong ordering, PR identity, or reopened ticket: %+v", got)
	}
	if !got.Sources.GitHubObservedAt.Equal(now.Add(-time.Minute)) || !got.Sources.LinearObservedAt.Equal(now) {
		t.Fatalf("unexpected source freshness: %+v", got.Sources)
	}
}

const emptyFixture = `{"sources":{"github_observed_at":"2026-11-18T02:00:00Z","linear_observed_at":"2026-11-18T02:00:00Z"},"pull_requests":[],"issues":[]}`

func TestReadSnapshotRejectsInvalidInput(t *testing.T) {
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	for name, input := range map[string]string{
		"malformed JSON":          `{`,
		"unknown field":           strings.Replace(emptyFixture, `"issues"`, `"tickets"`, 1),
		"missing list":            strings.Replace(emptyFixture, `,"issues":[]`, ``, 1),
		"multiple documents":      emptyFixture + ` {}`,
		"invalid PR":              strings.Replace(emptyFixture, `"pull_requests":[]`, `"pull_requests":[{"repo":"demo/api","number":0,"title":"Bad","state":"open"}]`, 1),
		"missing transition time": strings.Replace(emptyFixture, `"issues":[]`, `"issues":[{"id":"a","title":"Bad","state":"done"}]`, 1),
		"unknown state":           strings.Replace(emptyFixture, `"issues":[]`, `"issues":[{"id":"a","title":"Bad","state":"dnoe","state_changed_at":"2026-11-18T02:00:00Z"}]`, 1),
		"conflicting ticket tie":  strings.Replace(emptyFixture, `"issues":[]`, `"issues":[{"id":"a","title":"Same","state":"done","state_changed_at":"2026-11-18T02:00:00Z"},{"id":"a","title":"Same","state":"in_progress","state_changed_at":"2026-11-18T02:00:00Z"}]`, 1),
		"conflicting PR":          strings.Replace(emptyFixture, `"pull_requests":[]`, `"pull_requests":[{"repo":"demo/api","number":1,"title":"Same","state":"open"},{"repo":"demo/API","number":1,"title":"Same","state":"closed"}]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadSnapshot(strings.NewReader(input), now); err == nil {
				t.Fatal("expected invalid snapshot input to fail")
			}
		})
	}
}

func TestReadSnapshotEmptyLists(t *testing.T) {
	now := time.Date(2026, 11, 18, 2, 0, 0, 0, time.UTC)
	got, err := ReadSnapshot(strings.NewReader(emptyFixture), now)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"open_prs":[]`, `"in_progress":[]`, `"in_review":[]`, `"completed_last_24h":0`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %s in %s", want, data)
		}
	}
}
