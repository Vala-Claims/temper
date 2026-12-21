package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

func TestWatchPRsOptions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		interval string
		valid    bool
	}{{"0", false}, {"-1m", false}, {"59s", false}, {"1m", true}, {"5m", true}} {
		t.Run(tc.interval, func(t *testing.T) {
			calls := 0
			cmd := vctoWatchPRsCmd(func(ctx context.Context, repo, path string, out io.Writer) error {
				calls++
				if _, ok := ctx.Deadline(); !ok || repo != "acme/demo" || path != "test.json" {
					t.Fatal("bad poll arguments")
				}
				return nil
			})
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"--once", "--repo", "acme/demo", "--state", "test.json", "--interval", tc.interval})
			if err := cmd.Execute(); (err == nil) != tc.valid || (calls == 1) != tc.valid {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
	watch, _, err := vctoCmd().Find([]string{"watch-prs"})
	if err != nil || watch.Name() != "watch-prs" || watch.Flags().Lookup("interval").DefValue != "2m0s" {
		t.Fatal("missing command/default interval")
	}
}

func TestWatchPRsRetryAndStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	var log bytes.Buffer
	err := watchPRLoop(ctx, time.Millisecond, false, &log, func(context.Context) error {
		calls++
		if calls == 1 {
			return errors.New("offline")
		}
		cancel()
		return nil
	})
	if err != nil || calls != 2 || !bytes.Contains(log.Bytes(), []byte("offline")) {
		t.Fatalf("%v, calls=%d log=%s", err, calls, &log)
	}
	fail := errors.New("one shot failed")
	if err := watchPRLoop(t.Context(), time.Minute, true, io.Discard, func(context.Context) error { return fail }); !errors.Is(err, fail) {
		t.Fatal(err)
	}
}
