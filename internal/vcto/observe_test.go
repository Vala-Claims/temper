package vcto

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

func newTestObserverConfig(entry config.VCTODeploymentObserver) config.Config {
	return config.Config{VCTO: config.VCTO{Acceptance: config.VCTOAcceptance{Observers: map[string]config.VCTODeploymentObserver{"api-production": entry}}}}
}

func TestObserveDeploymentGCPIAPSshGit(t *testing.T) {
	cfg := newTestObserverConfig(config.VCTODeploymentObserver{
		Kind:       string(ObserverGCPIAPSshGit),
		Instance:   "cloud-demo",
		Zone:       "us-central1-c",
		Project:    "demo-project",
		SSHUser:    "deployer",
		RemotePath: "/home/deployer/projects/demo",
	})
	sha := strings.Repeat("a", 40)
	var capturedArgs []string
	runner := func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "gcloud" {
			t.Fatalf("expected gcloud, got %s", name)
		}
		capturedArgs = args
		return []byte(sha + "\n"), nil
	}
	clock := func() time.Time { return time.Date(2026, 11, 20, 22, 30, 0, 0, time.UTC) }
	got, err := observeDeployment(context.Background(), cfg, "api-production", "", clock, runner)
	if err != nil {
		t.Fatalf("observeDeployment: %v", err)
	}
	if got.Target != "api-production" || got.Revision != sha || got.At.IsZero() {
		t.Fatalf("unexpected observation: %+v", got)
	}
	// Verify the exact gcloud command shape so a regression in flag order fails
	// loudly rather than silently talking to the wrong host.
	joined := strings.Join(capturedArgs, " ")
	for _, want := range []string{
		"compute ssh",
		"deployer@cloud-demo",
		"--tunnel-through-iap",
		"--zone=us-central1-c",
		"--project=demo-project",
		"git -C /home/deployer/projects/demo rev-parse HEAD",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in gcloud args: %s", want, joined)
		}
	}
}

func TestObserveDeploymentRejectsBadRevision(t *testing.T) {
	cfg := newTestObserverConfig(config.VCTODeploymentObserver{Kind: string(ObserverGCPIAPSshGit), Instance: "h", Zone: "us-central1-c", Project: "p", SSHUser: "u", RemotePath: "/opt/app"})
	runner := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("not-a-sha\n"), nil
	}
	_, err := observeDeployment(context.Background(), cfg, "api-production", "", time.Now, runner)
	if err == nil || !strings.Contains(err.Error(), "40-character Git SHA") {
		t.Fatalf("expected revision validation error, got %v", err)
	}
}

func TestObserveDeploymentSshUserEnv(t *testing.T) {
	cfg := newTestObserverConfig(config.VCTODeploymentObserver{Kind: string(ObserverGCPIAPSshGit), Instance: "h", Zone: "us-central1-c", Project: "p", SSHUserEnv: "TEMPER_TEST_SSH_USER", RemotePath: "/opt/app"})
	t.Setenv("TEMPER_TEST_SSH_USER", "env-deployer")
	sha := strings.Repeat("b", 40)
	var capturedArgs []string
	runner := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		capturedArgs = args
		return []byte(sha), nil
	}
	got, err := observeDeployment(context.Background(), cfg, "api-production", "", time.Now, runner)
	if err != nil {
		t.Fatalf("observeDeployment: %v", err)
	}
	if got.Revision != sha {
		t.Fatalf("unexpected revision: %q", got.Revision)
	}
	if !strings.Contains(strings.Join(capturedArgs, " "), "env-deployer@") {
		t.Fatalf("ssh user from env not applied: %v", capturedArgs)
	}
}

func TestObserveDeploymentMissingTarget(t *testing.T) {
	cfg := config.Config{}
	runner := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, fmt.Errorf("should not run")
	}
	_, err := observeDeployment(context.Background(), cfg, "api-production", "", time.Now, runner)
	if err == nil || !strings.Contains(err.Error(), "no acceptance observer configured") {
		t.Fatalf("expected missing-observer error, got %v", err)
	}
}

func TestObserveDeploymentRejectsUnknownKind(t *testing.T) {
	cfg := newTestObserverConfig(config.VCTODeploymentObserver{Kind: "unsupported"})
	runner := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, fmt.Errorf("should not run")
	}
	_, err := observeDeployment(context.Background(), cfg, "api-production", "", time.Now, runner)
	if err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("expected unsupported-kind error, got %v", err)
	}
}

func TestObserveDeploymentValidatesConfigShape(t *testing.T) {
	runner := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, fmt.Errorf("should not run")
	}
	for _, tc := range []struct {
		name  string
		entry config.VCTODeploymentObserver
		hint  string
	}{
		{"bad instance", config.VCTODeploymentObserver{Kind: string(ObserverGCPIAPSshGit), Instance: "bad name"}, "GCE instance name"},
		{"bad zone", config.VCTODeploymentObserver{Kind: string(ObserverGCPIAPSshGit), Instance: "h", Zone: "us central1"}, "GCE zone"},
		{"bad project", config.VCTODeploymentObserver{Kind: string(ObserverGCPIAPSshGit), Instance: "h", Zone: "z", Project: ""}, "GCP project ID"},
		{"both ssh user and env", config.VCTODeploymentObserver{Kind: string(ObserverGCPIAPSshGit), Instance: "h", Zone: "z", Project: "p", SSHUser: "u", SSHUserEnv: "E", RemotePath: "/x"}, "not both"},
		{"neither ssh user nor env", config.VCTODeploymentObserver{Kind: string(ObserverGCPIAPSshGit), Instance: "h", Zone: "z", Project: "p", RemotePath: "/x"}, "ssh_user or ssh_user_env is required"},
		{"relative remote path", config.VCTODeploymentObserver{Kind: string(ObserverGCPIAPSshGit), Instance: "h", Zone: "z", Project: "p", SSHUser: "u", RemotePath: "relative"}, "absolute path"},
		{"remote path with metachars", config.VCTODeploymentObserver{Kind: string(ObserverGCPIAPSshGit), Instance: "h", Zone: "z", Project: "p", SSHUser: "u", RemotePath: "/opt/app;rm"}, "shell metacharacters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newTestObserverConfig(tc.entry)
			_, err := observeDeployment(context.Background(), cfg, "api-production", "", time.Now, runner)
			if err == nil || !strings.Contains(err.Error(), tc.hint) {
				t.Fatalf("expected %q in error, got %v", tc.hint, err)
			}
		})
	}
}
