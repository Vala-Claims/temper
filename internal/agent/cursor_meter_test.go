package agent

import (
	"strings"
	"testing"
)

func TestCursorModelMeter(t *testing.T) {
	cases := []struct {
		model string
		want  string
	}{
		{"composer-2.5", CursorMeterPlan},
		{"gpt-5.3-codex", CursorMeterPlan},
		{"GPT-5.6-Sol-High", CursorMeterPlan},
		{"COMPOSER-2.5", CursorMeterPlan},
		{"claude-sonnet-5-thinking-high", CursorMeterAddOn},
		{"claude-opus-5-1m", CursorMeterAddOn},
		{"grok-4.7-high", CursorMeterUnknown},
		{"cursor-grok-4.6-low", CursorMeterUnknown},
		{"auto", CursorMeterUnknown},
		{"test-model", CursorMeterUnknown},
		{"", CursorMeterUnknown},
		{"   composer-2.5  ", CursorMeterPlan},
	}
	for _, c := range cases {
		if got := CursorModelMeter(c.model); got != c.want {
			t.Errorf("CursorModelMeter(%q) = %q, want %q", c.model, got, c.want)
		}
	}
}

func TestGateCursorModel(t *testing.T) {
	for _, model := range []string{"composer-2.5", "gpt-5.3-codex"} {
		if err := GateCursorModel(model, false); err != nil {
			t.Errorf("plan model %q refused without confirmation: %v", model, err)
		}
		if err := GateCursorModel(model, true); err != nil {
			t.Errorf("plan model %q refused with confirmation: %v", model, err)
		}
	}
	err := GateCursorModel("claude-sonnet-5-thinking-high", false)
	if err == nil {
		t.Fatal("add-on model accepted without confirmation")
	}
	if !strings.Contains(err.Error(), "add-on") || !strings.Contains(err.Error(), "--cursor-add-on-ok") {
		t.Errorf("refusal does not name the meter and the confirmation flag: %v", err)
	}
	if err := GateCursorModel("claude-sonnet-5-thinking-high", true); err != nil {
		t.Errorf("confirmed add-on model refused: %v", err)
	}
	err = GateCursorModel("grok-4.7-high", false)
	if err == nil {
		t.Fatal("unknown-meter model accepted without confirmation")
	}
	if !strings.Contains(err.Error(), "unknown usage meter") {
		t.Errorf("unknown-meter refusal does not say the meter is unknown: %v", err)
	}
	if err := GateCursorModel("grok-4.7-high", true); err != nil {
		t.Errorf("confirmed unknown-meter model refused: %v", err)
	}
}
