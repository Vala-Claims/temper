package reflex

import (
	"context"
	"errors"
	"testing"
)

func TestJudgeFailureKind(t *testing.T) {
	if got := JudgeFailureKind(JudgeResult{}); got != "" {
		t.Fatalf("nil err: %q", got)
	}
	if got := JudgeFailureKind(JudgeResult{Err: context.DeadlineExceeded}); got != "timeout" {
		t.Fatalf("deadline: %q", got)
	}
	if got := JudgeFailureKind(JudgeResult{Used: true, Err: errors.New("bad json")}); got != "unusable" {
		t.Fatalf("used+err: %q", got)
	}
	if got := JudgeFailureKind(JudgeResult{Err: errors.New("connection refused")}); got != "provider" {
		t.Fatalf("transport: %q", got)
	}
}

func TestParseAssessmentUnrecognisedStateIsUnusable(t *testing.T) {
	a, err := parseAssessment(`{"state":"weird","score":0.5,"reasons":["x"]}`)
	if err == nil || a.State != Uncertain {
		t.Fatalf("want uncertain+err, got %+v %v", a, err)
	}
	if len(a.Reasons) == 0 || a.Reasons[len(a.Reasons)-1] != "judge-unrecognised-state" {
		t.Fatalf("reasons %v", a.Reasons)
	}
}
