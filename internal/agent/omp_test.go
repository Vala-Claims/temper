package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/Vala-Claims/temper/internal/term"
)

func TestOMPParseExport(t *testing.T) {
	out := `{"messages":[{"role":"user","content":"fix auth"},{"role":"assistant","content":"done","reasoning":"look around"}]}`
	ings, cur := parseOMPExport(out, ompCursor{})
	if cur.n != 2 {
		t.Fatalf("n=%d", cur.n)
	}
	var types []string
	for _, ing := range ings {
		types = append(types, ing.Type)
	}
	got := strings.Join(types, ",")
	want := "user.message,model.thinking,model.completed"
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
	more, cur2 := parseOMPExport(out, cur)
	if len(more) != 0 || cur2.n != 2 {
		t.Fatalf("delta %v %d", more, cur2.n)
	}
}

func TestOMPParseExportJSONL(t *testing.T) {
	out := "{\"role\":\"user\",\"content\":\"hi\"}\n{\"role\":\"assistant\",\"content\":\"hello\"}\n"
	ings, cur := parseOMPExport(out, ompCursor{})
	if cur.n != 2 || len(ings) != 2 {
		t.Fatalf("%+v %+v", ings, cur)
	}
	if ings[0].Type != "user.message" || ings[1].Type != "model.completed" {
		t.Fatalf("%+v", ings)
	}
}

func TestOMPCapabilities(t *testing.T) {
	o := NewOMP("omp", false)
	c, err := o.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !c.ToolCalls || !c.Resume {
		t.Fatalf("%+v", c)
	}
}

func TestOMPBindInjectPoll(t *testing.T) {
	var calls [][]string
	o := NewOMP("omp", true)
	o.LookPath = func(string) (string, error) { return "/bin/omp", nil }
	o.OpenTerm = func(argv []string, dir string) (*term.Handle, error) { return &term.Handle{}, nil }
	listN := 0
	o.Exec = func(_ context.Context, _ string, args []string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		switch {
		case containsArg(args, "session") && containsArg(args, "list"):
			listN++
			if listN == 1 {
				return `[{"id":"ses_old"}]`, nil
			}
			return `[{"id":"ses_new"},{"id":"ses_old"}]`, nil
		case containsArg(args, "export"):
			return `{"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"}]}`, nil
		case containsArg(args, "--resume") && containsArg(args, "Reflex replan"):
			return "ok", nil
		case containsArg(args, "--resume"):
			return "ok", nil
		default:
			return "", nil
		}
	}
	ctx := context.Background()
	if _, err := o.Start(ctx, TaskRequest{RunID: "r1", Workspace: "/tmp/ws", Prompt: "fix it"}); err != nil {
		t.Fatal(err)
	}
	id, ok := o.Discover(ctx)
	if !ok || id != "ses_new" {
		t.Fatalf("discover %s %v", id, ok)
	}
	if err := o.Inject(ctx, "Reflex replan"); err != nil {
		t.Fatal(err)
	}
	var sawResume bool
	for _, c := range calls {
		if containsArg(c, "--resume") && containsArg(c, "Reflex replan") {
			sawResume = true
		}
	}
	if !sawResume {
		t.Fatalf("inject args %v", calls)
	}
	evs, err := o.Poll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, e := range evs {
		types = append(types, e.Type)
	}
	joined := strings.Join(types, ",")
	if !strings.Contains(joined, "user.message") || !strings.Contains(joined, "model.completed") {
		t.Fatalf("poll %s", joined)
	}
}

func TestOMPInjectTypesIntoTUI(t *testing.T) {
	var typed []string
	o := NewOMP("omp", false)
	o.TypeTerm = func(text string) error { typed = append(typed, text); return nil }
	o.Bind("ses_1")
	if err := o.Inject(context.Background(), "Reflex replan"); err != nil {
		t.Fatal(err)
	}
	if len(typed) != 1 || typed[0] != "Reflex replan" {
		t.Fatalf("%v", typed)
	}
}

func TestOMPMissingBinary(t *testing.T) {
	o := NewOMP("omp", true)
	o.LookPath = func(string) (string, error) { return "", osErr("missing") }
	_, err := o.Start(context.Background(), TaskRequest{Workspace: "/tmp"})
	if err == nil || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("%v", err)
	}
}

func TestOMPLaunchArgs(t *testing.T) {
	got := strings.Join(ompLaunchArgs("", "", ""), " ")
	if got != "omp" {
		t.Fatal(got)
	}
	got = strings.Join(ompLaunchArgs("fix tests", "", "gpt-4"), " ")
	if !strings.Contains(got, "fix tests") || !strings.Contains(got, "gpt-4") {
		t.Fatal(got)
	}
	got = strings.Join(ompLaunchArgs("fix tests", "ses_1", ""), " ")
	if !strings.Contains(got, "--resume") || !strings.Contains(got, "ses_1") {
		t.Fatal(got)
	}
}

func TestOMPQueue(t *testing.T) {
	o := NewOMP("omp", false)
	close(o.snapDone)
	o.Queue(Ingest{Type: "user.message", Data: map[string]any{"text": "hi"}})
	evs, err := o.Poll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Type != "user.message" {
		t.Fatalf("%+v", evs)
	}
}
