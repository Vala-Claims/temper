package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/Vala-Claims/temper/internal/config"
	"github.com/Vala-Claims/temper/internal/vcto"
)

func vctoSetupCmd() *cobra.Command {
	var team, owner, repo, enricherURL, enricherModel, profile, dbPath string
	var estimate int
	var installSystemd, dryRun, installHarnesses bool
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Configure triage sweep and install 30m conductor timer (Linux)",
		Long:  "Writes vcto.triage to temper.yaml and optionally installs the 30m conductor timer. Idempotent — rerun to update routes.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath := configPath(cmd)
			if err := vcto.ValidateLinearProfile(profile); err != nil {
				return err
			}
			if strings.TrimSpace(dbPath) == "" {
				return fmt.Errorf("--db requires a ledger path")
			}
			if team == "" {
				return fmt.Errorf("--team is required (Linear team UUID, e.g. from `temper vcto linear directory --profile %s`)", profile)
			}
			loaded, err := config.Load(config.Flags{Config: cfgPath})
			if err != nil {
				return err
			}
			cfg := loaded.Config
			if len(cfg.VCTO.LinearTeams) == 0 {
				cfg.VCTO.LinearTeams = []string{team}
			} else {
				found := false
				for _, t := range cfg.VCTO.LinearTeams {
					if t == team {
						found = true
						break
					}
				}
				if !found {
					cfg.VCTO.LinearTeams = append(cfg.VCTO.LinearTeams, team)
				}
			}
			if cfg.VCTO.Triage == nil {
				cfg.VCTO.Triage = &config.VCTOTriage{}
			}
			if owner != "" {
				cfg.VCTO.Triage.DefaultOwner = owner
			}
			if repo != "" {
				cfg.VCTO.Triage.DefaultRepo = repo
			}
			if estimate != 0 {
				cfg.VCTO.Triage.DefaultEstimate = estimate
			}
			if enricherURL != "" || enricherModel != "" {
				if cfg.VCTO.Triage.Enricher == nil {
					cfg.VCTO.Triage.Enricher = &config.VCTOTriageEnricher{}
				}
				if enricherURL != "" {
					cfg.VCTO.Triage.Enricher.URL = enricherURL
				}
				if enricherModel != "" {
					cfg.VCTO.Triage.Enricher.Model = enricherModel
				}
			}
			if err := vcto.ValidateTriageConfig(*cfg.VCTO.Triage); err != nil {
				return err
			}
			targetPath := cfgPath
			if targetPath == "" {
				base, err := os.UserConfigDir()
				if err != nil {
					return fmt.Errorf("locate config dir: %w", err)
				}
				targetPath = filepath.Join(base, "temper", "temper.yaml")
			}
			var service string
			if installSystemd {
				if !dryRun && runtime.GOOS != "linux" {
					return fmt.Errorf("--install-systemd is only supported on Linux")
				}
				// A user service starts in $HOME, not in the setup shell's directory.
				if !cmd.Flags().Changed("db") {
					home, err := os.UserHomeDir()
					if err != nil {
						return err
					}
					dbPath = filepath.Join(home, vcto.DefaultLedgerPath)
				}
				if repo != "" {
					if _, err := vcto.Enroll([]string{repo}, cfg.VCTO.LinearTeams); err != nil {
						return err
					}
				}
				service, err = conductorService(profile, targetPath, dbPath, repo)
				if err != nil {
					return err
				}
			}
			if dryRun {
				y, _ := yaml.Marshal(cfg)
				fmt.Fprintln(cmd.OutOrStdout(), "# dry-run: would write", targetPath)
				fmt.Fprintln(cmd.OutOrStdout(), string(y))
				if installSystemd {
					fmt.Fprintln(cmd.OutOrStdout(), "# dry-run: would install systemd units to ~/.config/systemd/user/")
					fmt.Fprint(cmd.OutOrStdout(), service)
				}
				if installHarnesses {
					fmt.Fprintln(cmd.OutOrStdout(), "# dry-run: would install harnesses (omp, opencode, cursor, Muse, codex) — cloud models only")
				}
				return nil
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
				return err
			}
			y, err := yaml.Marshal(cfg)
			if err != nil {
				return err
			}
			if err := os.WriteFile(targetPath, y, 0o600); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", targetPath)
			if installHarnesses {
				if err := installHarnessesImpl(cmd); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "harness install warning: %v\n", err)
				}
			}
			if installSystemd {
				if err := installSystemdUnits(cmd, service); err != nil {
					return err
				}
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "next: temper vcto linear connect --profile", profile)
				fmt.Fprintln(cmd.OutOrStdout(), "      temper vcto triage sweep --profile", profile, "--db", dbPath, "(preview)")
				fmt.Fprintln(cmd.OutOrStdout(), "      add --apply after verifying, or rerun with --install-systemd")
			}
			printVCTOChecklist(cmd)
			return nil
		},
	}
	cmd.Flags().StringVar(&team, "team", "", "Linear team UUID (required)")
	cmd.Flags().StringVar(&profile, "profile", "default", "Linear MCP OAuth profile for the conductor")
	cmd.Flags().StringVar(&dbPath, "db", vcto.DefaultLedgerPath, "shared VCTO ledger (timer default relative to home)")
	cmd.Flags().StringVar(&owner, "owner", "", "default assignee UUID for new triage")
	cmd.Flags().StringVar(&repo, "repo", "", "default repository OWNER/REPO for triage")
	cmd.Flags().IntVar(&estimate, "estimate", 0, "default Fibonacci estimate (1,2,3,5)")
	cmd.Flags().StringVar(&enricherURL, "enricher-url", "", "OpenAI-compatible enricher URL (e.g. https://model.example.org/v1)")
	cmd.Flags().StringVar(&enricherModel, "enricher-model", "", "enricher model (e.g. qwen4-35b-a3b)")
	cmd.Flags().BoolVar(&installSystemd, "install-systemd", false, "install 30m conductor timer (Linux only)")
	cmd.Flags().BoolVar(&installHarnesses, "install-harnesses", false, "install harness CLIs (omp, opencode, cursor, Muse, codex) — cloud models only")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print what would be written without changing files")
	_ = cmd.MarkFlagRequired("team")
	return cmd
}

// printVCTOChecklist lists the rest of the unattended VCTO automation that
// setup does not install itself: unit templates live in deploy/systemd/ in
// the source tree, policies in the vcto config dir. `temper doctor` verifies
// the same surface afterwards.
func printVCTOChecklist(cmd *cobra.Command) {
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, "VCTO automation checklist (units from deploy/systemd/, policies in ~/.config/temper/vcto/):")
	for _, unit := range doctorUnits {
		fmt.Fprintln(out, "  install+enable:", unit)
	}
	fmt.Fprintln(out, "  more units (oneshot services/timers): temper-pr-dispatch.service, temper-pr-review.service,")
	fmt.Fprintln(out, "    temper-pr-merge.service, temper-pr-fix.service, temper-pr-comment-fix.service,")
	fmt.Fprintln(out, "    temper-triage.service, temper-worker-health.service, temper-alerts.{service,timer}")
	for _, name := range doctorPolicyFiles {
		fmt.Fprintln(out, "  policy:", name)
	}
	fmt.Fprintln(out, "  verify with: temper doctor")
}

// conductorService renders the same single pass for dry-run and installation.
// systemd expands specifiers and environment variables even inside quotes.
func conductorService(profile, cfgPath, dbPath, repo string) (string, error) {
	bin, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate temper executable: %w", err)
	}
	cfgPath, err = filepath.Abs(cfgPath)
	if err != nil {
		return "", err
	}
	dbPath, err = filepath.Abs(dbPath)
	if err != nil {
		return "", err
	}
	escape := strings.NewReplacer("%", "%%", "$", "$$")
	quote := func(path string) string { return strconv.Quote(escape.Replace(path)) }
	start := quote(bin) + " vcto conductor --triage --review --once --profile " + profile +
		" --config " + quote(cfgPath) + " --db " + quote(dbPath)
	if repo != "" {
		start += " --repo " + repo
	}
	return `[Unit]
Description=Temper conductor (30m, triage + review)

[Service]
Type=oneshot
UMask=0077
TimeoutStartSec=15min
ExecStart=` + start + "\n", nil
}

func installSystemdUnits(cmd *cobra.Command, service string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o700); err != nil {
		return err
	}
	timer := `[Unit]
Description=Run Temper conductor every 30m

[Timer]
OnCalendar=*:00/30
Persistent=true

[Install]
WantedBy=timers.target
`
	for _, p := range []struct{ name, body string }{
		{"temper-conductor.service", service},
		{"temper-conductor.timer", timer},
	} {
		path := filepath.Join(unitDir, p.name)
		if err := os.WriteFile(path, []byte(p.body), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", path)
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return fmt.Errorf("units written but cannot enable timer: %w", err)
	}
	for _, args := range [][]string{
		{"--user", "daemon-reload"},
		{"--user", "enable", "--now", "temper-conductor.timer"},
	} {
		c := exec.Command("systemctl", args...)
		c.Stdout = cmd.OutOrStdout()
		c.Stderr = cmd.ErrOrStderr()
		if err := c.Run(); err != nil {
			return fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
		}
	}
	fmt.Fprintln(cmd.OutOrStdout(), "timer enabled: systemctl --user list-timers temper-conductor.timer")
	if _, err := exec.LookPath("loginctl"); err == nil {
		c := exec.Command("loginctl", "show-user", os.Getenv("USER"), "-p", "Linger")
		_ = c.Run()
	}
	if cmd.Flags().Changed("enricher-url") {
		u, _ := cmd.Flags().GetString("enricher-url")
		fmt.Fprintln(cmd.OutOrStdout(), "enricher configured — ensure", u, "is reachable over Tailscale")
	}
	return nil
}

func installHarnessesImpl(cmd *cobra.Command) error {
	fmt.Fprintln(cmd.OutOrStdout(), "checking harnesses (omp, opencode, cursor, Muse, codex) — cloud models only, no local inference")
	harnesses := []struct{ bin, hint string }{
		{"omp", "go install github.com/james-see/omp/cmd/omp@latest"},
		{"opencode", "curl -fsSL https://opencode.ai/install | bash"},
		{"cursor", "curl -fsSL https://cursor.com/install.sh | bash"},
		{"Muse", "npm install -g @anthropic-ai/claude-code"},
		{"codex", "npm install -g @openai/codex"},
	}
	missing := 0
	for _, h := range harnesses {
		if _, err := exec.LookPath(h.bin); err != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "  %s: missing — %s\n", h.bin, h.hint)
			missing++
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "  %s: ok\n", h.bin)
		}
	}
	if missing > 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "run deploy/install-harnesses.sh to install missing harnesses (see deploy/install-harnesses.sh)")
	}
	// Also extend doctor to surface this — no hard fail, just guidance
	return nil
}
