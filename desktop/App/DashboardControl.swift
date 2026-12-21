import SwiftUI
import TemperCore

extension FactoryDashboard {
    /// factorySection renders the operator's stop control: one amber
    /// factory-pause banner + switch wired to the ledger through the pause
    /// CLI. The switch agrees with `vcto pause list` because it *is* the
    /// same ledger-held state re-read after every action; toggling on sets
    /// a 1-hour auto-expiring pause with a stated reason (extend via the
    /// CLI), toggling off lifts it. Running work is never touched — a
    /// pause only stops new dispatches.
    func factorySection() -> some View {
        section("Factory control") {
            VStack(alignment: .leading, spacing: 8) {
                let factory = activePauses.flatMap { FactoryPause.factoryRow(in: $0) }
                HStack(spacing: 10) {
                    Circle()
                        .fill(factory == nil ? Color.green : Color.orange)
                        .frame(width: 9, height: 9)
                    Text(verbatim: factory.map { pause in
                        "paused until \(pause.until.formatted(date: .abbreviated, time: .shortened))"
                    } ?? "flowing")
                        .font(.body.bold())
                    Spacer()
                    Toggle("Factory pause", isOn: Binding(
                        get: { factory != nil },
                        set: { on in setFactoryPause(on) }
                    ))
                    .toggleStyle(.switch)
                    .disabled(pauseBusy || activePauses == nil)
                }
                if let reason = factory?.reason {
                    Text(verbatim: "reason: \(reason)")
                        .font(.caption.monospaced())
                        .foregroundStyle(.orange)
                        .lineLimit(2)
                    Text("New dispatches are refused for every worker until the expiry; running work is never touched.")
                        .font(.caption2).foregroundStyle(.secondary)
                } else {
                    Text("Dispatches flow. Pausing stops NEW dispatches only — running work is never touched, and the pause auto-expires in 1 hour when set from here (extend with the CLI).")
                        .font(.caption2).foregroundStyle(.secondary)
                }
                if pauseBusy {
                    Text("Applying…").font(.caption).foregroundStyle(.secondary)
                }
                if let note = pauseNote {
                    Text(verbatim: note).font(.caption).foregroundStyle(.red)
                }
                HStack(spacing: 8) {
                    Button(conductorBusy ? "Conductor…" : "Conductor pass (preview)") { runConductor(apply: false) }
                        .disabled(conductorBusy)
                    Button("Conductor pass (apply)") { runConductor(apply: true) }
                        .disabled(conductorBusy)
                }
                if let note = conductorNote {
                    Text(verbatim: note).font(.caption).foregroundStyle(.orange).lineLimit(4)
                }
                if let report = conductorReport {
                    Text(verbatim: "\(report.repo) · PRs \(report.openPRs) · review \(report.inReview) · progress \(report.inProgress) · workers \(report.activeWorkers)")
                        .font(.caption.monospaced()).foregroundStyle(.secondary)
                    if let banner = report.reviewBanner {
                        Text(verbatim: banner)
                            .font(.caption).foregroundStyle(.secondary)
                    }
                    Text(verbatim: "observed \(report.observedAt)")
                        .font(.caption2).foregroundStyle(.secondary)
                }
            }
        }
        .task { pauseRefresh() }
    }

    private func pauseRefresh() {
        guard let path = temperPath() else {
            pauseNote = "The temper CLI was not found; install it (go install github.com/Vala-Claims/temper/cmd/temper@latest) to control pauses."
            activePauses = nil
            return
        }
        pauseBusy = true
        Task {
            defer { pauseBusy = false }
            let result = await panelRun(path: path, args: ["vcto", "pause", "list"])
            if result.ok, let data = result.stdout, let decoded = try? FactoryPause.decodeList(data) {
                pauseNote = nil
                activePauses = decoded
            } else {
                let stderr = trimStderr(result.stderr)
                pauseNote = stderr.isEmpty ? "temper vcto pause list did not answer." : stderr
                activePauses = nil
            }
        }
    }

    private func setFactoryPause(_ on: Bool) {
        guard let path = temperPath() else {
            pauseNote = "The temper CLI was not found."
            return
        }
        pauseBusy = true
        pauseNote = nil
        let args: [String]
        if on {
            args = ["vcto", "pause", "--scope", "factory",
                    "--until", ISO8601DateFormatter().string(from: Date().addingTimeInterval(3600)),
                    "--reason", "paused from dashboard (auto-expires in 1h)", "--confirm"]
        } else {
            args = ["vcto", "pause", "lift", "--scope", "factory", "--confirm"]
        }
        Task {
            defer { pauseBusy = false }
            if await panelRun(path: path, args: args).ok == false {
                pauseNote = "The pause write did not verify; the shown state is the last confirmed one."
            }
            // The verified state is whatever the ledger re-read says next.
            pauseRefresh()
        }
    }

    /// runConductor runs one `temper vcto conductor --once` pass over the
    /// selected repo; apply mode adds the Slack review channel and reviewer.
    private func runConductor(apply: Bool) {
        guard let path = temperPath() else {
            conductorNote = "The temper CLI was not found."
            return
        }
        let repoName = repo ?? snapshot?.activeRepo ?? ""
        guard !repoName.isEmpty else {
            conductorNote = "Select a repository first."
            return
        }
        conductorReport = nil
        conductorBusy = true
        conductorNote = nil
        Task {
            defer { conductorBusy = false }
            var args = ["vcto", "conductor", "--repo", repoName, "--once", "--json"]
            if let snap = snapshot {
                for team in resolvedEnrolledTeams(for: snap) {
                    args += ["--linear-team", team]
                }
            }
            if apply {
                let channel = DashboardPreferences.reviewChannel.trimmingCharacters(in: .whitespaces)
                let reviewer = DashboardPreferences.reviewReviewer.trimmingCharacters(in: .whitespaces)
                guard !channel.isEmpty, !reviewer.isEmpty else {
                    conductorNote = "Set the Slack channel and reviewer in Settings."
                    return
                }
                args += ["--apply", "--channel", channel, "--reviewer", reviewer]
            }
            let result = await panelRun(path: path, args: args)
            let stderr = trimStderr(result.stderr)
            if result.ok, let data = result.stdout, let parsed = ConductorReport.decode(data) {
                conductorReport = parsed
                conductorNote = nil
            } else if result.ok {
                conductorNote = "Unsupported conductor report. Check the CLI version and current state before retrying."
            } else if cliUnknownFlag(stderr, flag: "--json") {
                conductorNote = "Update the temper CLI to use versioned conductor reports."
            } else {
                conductorNote = stderr.isEmpty ? "Conductor did not answer." : stderr
            }
        }
    }
}
