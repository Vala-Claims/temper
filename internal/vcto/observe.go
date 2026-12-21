package vcto

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/Vala-Claims/temper/internal/config"
)

// DeploymentObservation names the deployed revision for one target at an
// observed time. The JSON shape intentionally matches the `before` and `after`
// entries in the acceptance evidence bundle so an operator can concatenate
// two observations from any acceptance runner into one bundle without
// transforming field names.
type DeploymentObservation struct {
	Target   string    `json:"target"`
	Revision string    `json:"revision"`
	At       time.Time `json:"at"`
}

// ObserverKind is the discriminator declared on each config entry so new
// deployment attestation mechanisms can be added without changing existing
// ones.
type ObserverKind string

const (
	// ObserverGCPIAPSshGit reads the deployed Git SHA from a GCE instance
	// reached over IAP tunnel SSH. Matches the attestation already performed
	// by the deployment workflow for hosts without public IPs.
	ObserverGCPIAPSshGit ObserverKind = "gcp-iap-ssh-git"
)

// deploymentObserver is the internal interface each observer kind implements.
// Everything the CLI consumes goes through ObserveDeployment, which resolves
// the right implementation from config.
type deploymentObserver interface {
	Observe(ctx context.Context, target string, clock func() time.Time) (DeploymentObservation, error)
}

var gcpIdentifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,62}$`)

// ObserveDeployment looks up the observer configured for the named target
// and runs it. It is a pure read: no instance mutation, no state change.
// Repositories declare their attestation mechanism in config, so Temper does
// not hard-code any one repo's deployment shape. expectedRevision (optional)
// asks the observer to attest one specific merged commit rather than the
// current tip — required on active branches where the tip moves.
func ObserveDeployment(ctx context.Context, cfg config.Config, target, expectedRevision string) (DeploymentObservation, error) {
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).Output()
	}
	return observeDeployment(ctx, cfg, target, expectedRevision, time.Now, run)
}

type runner func(ctx context.Context, name string, args ...string) ([]byte, error)

func observeDeployment(ctx context.Context, cfg config.Config, target, expectedRevision string, clock func() time.Time, run runner) (DeploymentObservation, error) {
	if !teamPattern.MatchString(target) {
		return DeploymentObservation{}, fmt.Errorf("target must be a stable identifier (letters, digits, underscore, dash)")
	}
	raw, ok := cfg.VCTO.Acceptance.Observers[target]
	if !ok {
		return DeploymentObservation{}, fmt.Errorf("no acceptance observer configured for target %q under vcto.acceptance.observers", target)
	}
	observer, err := resolveObserver(ObserverKind(raw.Kind), raw, run, expectedRevision)
	if err != nil {
		return DeploymentObservation{}, fmt.Errorf("resolve observer for target %q: %w", target, err)
	}
	return observer.Observe(ctx, target, clock)
}

// resolveObserver dispatches to the right observer impl for a config entry.
// Add new kinds here; CLI and resolve code stay unchanged.
func resolveObserver(kind ObserverKind, cfg config.VCTODeploymentObserver, run runner, expectedRevision string) (deploymentObserver, error) {
	switch kind {
	case ObserverGCPIAPSshGit:
		return newGCPIAPSshGitObserver(cfg, run)
	case ObserverGitRevision:
		return newGitRevisionObserver(cfg, run, expectedRevision)
	case "":
		return nil, fmt.Errorf("observer kind is required")
	default:
		return nil, fmt.Errorf("observer kind %q is not supported", kind)
	}
}

// gcpIAPSshGitObserver reads the deployed Git SHA from a path on a GCE
// instance via IAP SSH. Matches the deployment workflow attestation, which
// shells `git -C PATH rev-parse HEAD` on the production instance.
type gcpIAPSshGitObserver struct {
	cfg config.VCTODeploymentObserver
	run runner
}

func newGCPIAPSshGitObserver(cfg config.VCTODeploymentObserver, run runner) (*gcpIAPSshGitObserver, error) {
	if !gcpIdentifier.MatchString(cfg.Instance) {
		return nil, fmt.Errorf("instance must be a GCE instance name")
	}
	if !gcpIdentifier.MatchString(cfg.Zone) {
		return nil, fmt.Errorf("zone must be a GCE zone")
	}
	if !gcpIdentifier.MatchString(cfg.Project) {
		return nil, fmt.Errorf("project must be a GCP project ID")
	}
	if cfg.SSHUser == "" && cfg.SSHUserEnv == "" {
		return nil, fmt.Errorf("either ssh_user or ssh_user_env is required")
	}
	if cfg.SSHUser != "" && cfg.SSHUserEnv != "" {
		return nil, fmt.Errorf("set either ssh_user or ssh_user_env, not both")
	}
	if !strings.HasPrefix(cfg.RemotePath, "/") || strings.Contains(cfg.RemotePath, "..") || strings.ContainsAny(cfg.RemotePath, "'\";\n\t ") {
		return nil, fmt.Errorf("remote_path must be an absolute path without shell metacharacters")
	}
	return &gcpIAPSshGitObserver{cfg: cfg, run: run}, nil
}

func (o *gcpIAPSshGitObserver) Observe(ctx context.Context, target string, clock func() time.Time) (DeploymentObservation, error) {
	sshUser := o.cfg.SSHUser
	if sshUser == "" {
		sshUser = os.Getenv(o.cfg.SSHUserEnv)
		if sshUser == "" {
			return DeploymentObservation{}, fmt.Errorf("%s is not set in the environment", o.cfg.SSHUserEnv)
		}
	}
	if !teamPattern.MatchString(sshUser) {
		return DeploymentObservation{}, fmt.Errorf("resolved ssh user is not a stable identifier")
	}
	before := clock().UTC()
	// `git -C <path> rev-parse HEAD` is read-only; any mutation attempt would
	// fail in the attestation check downstream, but we also keep the remote
	// command minimal so the IAP tunnel can be audited easily.
	remote := fmt.Sprintf("git -C %s rev-parse HEAD", o.cfg.RemotePath)
	out, err := o.run(ctx, "gcloud",
		"compute", "ssh",
		fmt.Sprintf("%s@%s", sshUser, o.cfg.Instance),
		"--tunnel-through-iap",
		"--zone="+o.cfg.Zone,
		"--project="+o.cfg.Project,
		"--command", remote,
	)
	if err != nil {
		return DeploymentObservation{}, fmt.Errorf("read deployed revision via IAP SSH: %w", err)
	}
	revision := strings.TrimSpace(strings.TrimRight(string(out), "\r\n"))
	if !gitHubHead.MatchString(revision) {
		return DeploymentObservation{}, fmt.Errorf("remote did not return a 40-character Git SHA: %q", revision)
	}
	after := clock().UTC()
	if after.Before(before) {
		after = before
	}
	return DeploymentObservation{Target: target, Revision: revision, At: after}, nil
}

// EncodeObservation serializes an observation in the same stable JSON shape
// used by the acceptance bundle's `before` and `after` entries.
func EncodeObservation(o DeploymentObservation) ([]byte, error) {
	return json.MarshalIndent(o, "", "  ")
}
