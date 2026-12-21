import SwiftUI
import TemperCore

extension FactoryDashboard {
    /// workSection renders what is actually running right now: held claims
    /// from the ledger, recent runs from the run store, and the one control
    /// the panel offers — `dispatch resolve`, whose gate refuses anything
    /// that isn't a verifiably terminal run, rendered verbatim. The panel
    /// runs inside the snapshot's checkout so cwd-relative ledger and run
    /// store paths resolve to the same ones the CLI uses.
    func workSection(_ snapshot: Snapshot?) -> some View {
        section("Current work") {
            VStack(alignment: .leading, spacing: 8) {
                if let note = workNote {
                    Text(verbatim: note).font(.caption).foregroundStyle(.orange)
                }
                HStack(spacing: 8) {
                    Text("Run ID for resolve:").font(.caption).foregroundStyle(.secondary)
                    TextField("run id from the runs table", text: $resolveRunID)
                        .textFieldStyle(.roundedBorder)
                        .font(.caption.monospaced())
                        .frame(maxWidth: 260)
                    Button("Refresh") { workReload() }
                        .disabled(workBusy)
                }
                if let claims = workClaims {
                    let scoped = filteredClaims(claims)
                    let held = scoped.filter(\.held)
                    if held.isEmpty && scoped.isEmpty {
                        empty("No reservation claims recorded for this scope.")
                    } else {
                        Text(verbatim: "\(held.count) held of \(scoped.count) claims")
                            .font(.caption).foregroundStyle(.secondary)
                        ForEach(held) { claim in
                            claimRow(claim)
                        }
                    }
                }
                let external = workExternal ?? snapshot?.externalSessions
                if let external, !external.isEmpty {
                    Text("External sessions").font(.caption.bold()).foregroundStyle(.secondary)
                    ForEach(external.prefix(8)) { session in
                        externalSessionRow(session)
                    }
                }
                // MARK: Dispatch preview / launch
                VStack(alignment: .leading, spacing: 6) {
                    Text("Dispatch").font(.caption.bold()).foregroundStyle(.secondary)
                    HStack(spacing: 8) {
                        Button("Preview dispatch") { dispatchPreviewRun() }
                            .disabled(dispatchBusy)
                        if let result = dispatchPreview {
                            Text(verbatim: "state: \(result.state)").font(.caption.monospaced()).foregroundStyle(.secondary)
                            if let selected = result.selected {
                                Text(verbatim: "selected: \(selected.worker) (\(selected.agent)/\(selected.provider))").font(.caption.monospaced()).foregroundStyle(.secondary)
                            }
                        }
                    }
                    if let result = dispatchPreview, !result.checks.isEmpty {
                        ForEach(result.checks) { check in
                            Text(verbatim: "\(check.worker): \(check.reason)").font(.caption2.monospaced()).foregroundStyle(.secondary)
                        }
                    }
                    if let note = dispatchNote {
                        Text(verbatim: note).font(.caption).foregroundStyle(.orange).lineLimit(3)
                    }
                    HStack(spacing: 8) {
                        TextField("job id", text: $dispatchJob).textFieldStyle(.roundedBorder).font(.caption.monospaced()).frame(maxWidth: 180)
                        TextField("worker", text: $dispatchWorker).textFieldStyle(.roundedBorder).font(.caption.monospaced()).frame(maxWidth: 120)
                        TextField("model", text: $dispatchModel).textFieldStyle(.roundedBorder).font(.caption.monospaced()).frame(maxWidth: 160)
                    }
                    TextField("goal", text: $dispatchGoal).textFieldStyle(.roundedBorder).font(.caption.monospaced())
                    Button("Launch dispatch") { dispatchLaunchRun() }
                        .disabled(dispatchBusy || dispatchJob.trimmingCharacters(in: .whitespaces).isEmpty || dispatchWorker.trimmingCharacters(in: .whitespaces).isEmpty || dispatchModel.trimmingCharacters(in: .whitespaces).isEmpty || dispatchGoal.trimmingCharacters(in: .whitespaces).isEmpty)
                }
                .padding(.top, 4)
                if let runs = workRuns {
                    Text("Recent runs").font(.caption.bold()).foregroundStyle(.secondary)
                        .padding(.top, external?.isEmpty == false ? 4 : 0)
                    ForEach(runs.prefix(5)) { run in
                        card {
                            HStack(spacing: 6) {
                                Text(verbatim: run.id).font(.caption.monospaced().bold())
                                Text(verbatim: run.state).font(.caption2).foregroundStyle(.secondary)
                            }
                            Text(verbatim: "\(run.agent)/\(run.model) · started \(run.createdAt?.formatted(date: .omitted, time: .shortened) ?? "?")")
                                .font(.caption2.monospaced()).foregroundStyle(.secondary)
                            Text(verbatim: run.goal).font(.caption).lineLimit(2)
                            if let n = run.pendingPrompts, n > 0 {
                                Text(verbatim: "\(n) prompt\(n == 1 ? "" : "s") waiting\(run.draft.map { " · draft: \($0)" } ?? "")")
                                    .font(.caption2).foregroundStyle(.orange)
                            }
                        }
                    }
                }
            }
        }
        .task { workReload() }
    }

    private func externalSessionRow(_ session: Snapshot.ExternalSession) -> some View {
        card {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(verbatim: session.agent).font(.caption.bold())
                if session.scoped {
                    Text("scoped").font(.caption2).foregroundStyle(.secondary)
                } else {
                    Label("unscoped", systemImage: "eye")
                        .labelStyle(.titleAndIcon).font(.caption2).foregroundStyle(.orange)
                }
                Text(verbatim: session.label ?? session.sessionID ?? "session")
                    .font(.caption.monospaced())
                    .lineLimit(1)
                    .foregroundStyle(.secondary)
            }
        }
    }

    private func claimRow(_ claim: DispatchClaim) -> some View {
        let stale: Bool = {
            guard claim.heldSinceKnown, let since = claim.heldSince else { return false }
            return since.addingTimeInterval(3600) < Date.now
        }()
        return card {
            HStack(spacing: 8) {
                Text(verbatim: claim.job).font(.body.bold())
                Text(verbatim: "· worker \(claim.worker)").foregroundStyle(.secondary)
                Text(verbatim: "· \(claim.repo)")
                if stale {
                    Label("held > 1h", systemImage: "exclamationmark.triangle").labelStyle(.titleAndIcon)
                        .font(.caption).foregroundStyle(.orange)
                }
                Spacer()
                Button("Resolve") { resolveClaim(claim) }
                    .disabled(workBusy || resolveRunID.trimmingCharacters(in: .whitespaces).isEmpty)
            }
            .font(.caption)
            Text(verbatim: heldLine(claim))
                .font(.caption2.monospaced()).foregroundStyle(.secondary)
            if let note = resolveNotes[claim.job] {
                let isRelease = note.lowercased().contains("released")
                Text(verbatim: note).font(.caption2.monospaced())
                    .foregroundStyle(isRelease ? Color.secondary : Color.red)
                    .lineLimit(3)
            }
        }
    }

    private func heldLine(_ claim: DispatchClaim) -> String {
        var parts = ["role \(claim.role)"]
        if claim.heldSinceKnown, let since = claim.heldSince {
            parts.append("held since \(since.formatted(date: .omitted, time: .shortened)) (lease \(claim.leaseUntil.formatted(date: .omitted, time: .shortened)))")
        } else {
            parts.append("held since unknown (claim predates ledger timestamps)")
        }
        return parts.joined(separator: " · ")
    }


    private func filteredClaims(_ claims: [DispatchClaim]) -> [DispatchClaim] {
        guard let repo else { return claims }
        return claims.filter { $0.repo.caseInsensitiveCompare(repo) == .orderedSame }
    }

    func workReload() {
        guard let path = temperPath() else {
            workNote = "The temper CLI was not found; install it (go install github.com/Vala-Claims/temper/cmd/temper@latest)."
            workClaims = nil
            workRuns = nil
            return
        }
        workBusy = true
        Task {
            defer { workBusy = false }
            let cwd = panelWorkingDirectory
            let claimsResult = await panelRun(path: path, args: ["vcto", "dispatch", "claims"])
            let runsPath = cwd.map { ($0 as NSString).appendingPathComponent(".temper/temper.db") } ?? ""
            if let claimsData = claimsResult.stdout, let decoded = try? DispatchClaim.decodeList(claimsData) {
                workClaims = decoded
            } else if claimsResult.ok {
                workClaims = []
            } else {
                workNote = trimStderr(claimsResult.stderr)
            }
            var runsArgs = ["vcto", "runs", "list", "--limit", "20"]
            if !runsPath.isEmpty && FileManager.default.fileExists(atPath: runsPath) {
                runsArgs += ["--root", cwd ?? ""]
            }
            let runsResult = await panelRun(path: path, args: runsArgs, cwd: cwd)
            if let runsData = runsResult.stdout, let decoded = try? RunSummary.decodeList(runsData) {
                workRuns = decoded
                workNote = nil
            } else {
                workRuns = nil
            }
            let checkout = DashboardPreferences.checkoutPath(matching: repo).trimmingCharacters(in: .whitespacesAndNewlines)
            if !checkout.isEmpty {
                let probe = await panelRun(path: path, args: ["vcto", "workers", "probe", "--checkout", checkout], cwd: nil)
                if let data = probe.stdout, let report = try? OccupancyReport.decode(data) {
                    workExternal = report.externalSessions
                } else if !probe.ok {
                    workNote = trimStderr(probe.stderr)
                }
            } else {
                workExternal = nil
            }
        }
    }

    /// resolveClaim drives `dispatch resolve --confirm`; the CLI gate reads
    /// the run store itself and refuses non-terminal or missing runs — the
    /// panel renders that refusal verbatim instead of a toast.
    private func resolveClaim(_ claim: DispatchClaim) {
        guard let path = temperPath() else { return }
        let runID = resolveRunID.trimmingCharacters(in: .whitespaces)
        workBusy = true
        Task {
            defer { workBusy = false }
            let result = await panelRun(
                path: path,
                args: ["vcto", "dispatch", "resolve", "--job", claim.job, "--repo", claim.repo,
                       "--worker", claim.worker, "--run-id", runID, "--confirm"])
            if result.ok {
                resolveNotes[claim.job] = "released; capacity available again. \(trimStderr(result.stderr))"
            } else {
                let message = trimStderr(result.stderr)
                resolveNotes[claim.job] = message.isEmpty ? "resolve did not answer." : message
            }
            workReload()
        }
    }

    /// dispatchPreviewRun shells out to `temper vcto dispatch` (read-only) and
    /// decodes the chosen worker plus per-worker eligibility checks.
    private func dispatchPreviewRun() {
        guard let path = temperPath() else {
            dispatchNote = "The temper CLI was not found."
            return
        }
        let inventory = DashboardPreferences.workersInventoryPath.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !inventory.isEmpty, FileManager.default.fileExists(atPath: inventory) else {
            dispatchNote = "No workers inventory; sync or configure one in Settings."
            return
        }
        dispatchBusy = true
        dispatchNote = nil
        Task {
            defer { dispatchBusy = false }
            let result = await panelRun(path: path, args: ["vcto", "dispatch", "--fixture", inventory], cwd: panelWorkingDirectory)
            let stderr = trimStderr(result.stderr)
            if result.ok, let data = result.stdout, let decoded = try? DispatchDecision.decode(data) {
                dispatchPreview = decoded
                dispatchNote = nil
            } else if result.ok {
                dispatchNote = "Dispatch answered but the output did not decode; check the CLI version."
            } else {
                dispatchNote = stderr.isEmpty ? "Dispatch did not answer." : stderr
            }
        }
    }

    /// dispatchLaunchRun shells out to `temper vcto dispatch launch` with the
    /// operator-approved fields. The CLI enforces fresh health/capacity/quota
    /// and refuses an untrusted checkout; its refusal is surfaced verbatim.
    private func dispatchLaunchRun() {
        guard let path = temperPath() else {
            dispatchNote = "The temper CLI was not found."
            return
        }
        let inventory = DashboardPreferences.workersInventoryPath.trimmingCharacters(in: .whitespacesAndNewlines)
        let checkout = DashboardPreferences.checkoutPath(matching: repo).trimmingCharacters(in: .whitespacesAndNewlines)
        let job = dispatchJob.trimmingCharacters(in: .whitespaces)
        let worker = dispatchWorker.trimmingCharacters(in: .whitespaces)
        let model = dispatchModel.trimmingCharacters(in: .whitespaces)
        let goal = dispatchGoal.trimmingCharacters(in: .whitespaces)
        guard !inventory.isEmpty, !checkout.isEmpty, !job.isEmpty, !worker.isEmpty, !model.isEmpty, !goal.isEmpty else {
            dispatchNote = "Fill job, worker, model, and goal; configure a checkout in Settings."
            return
        }
        dispatchBusy = true
        dispatchNote = nil
        Task {
            defer { dispatchBusy = false }
            let result = await panelRun(path: path, args: [
                "vcto", "dispatch", "launch",
                "--workers", inventory,
                "--checkout", checkout,
                "--job", job,
                "--worker", worker,
                "--model", model,
                "--goal", goal,
            ], cwd: panelWorkingDirectory)
            let stderr = trimStderr(result.stderr)
            if result.ok {
                dispatchNote = "Dispatch launched."
                workReload()
            } else {
                dispatchNote = stderr.isEmpty ? "Dispatch launch did not answer." : stderr
            }
        }
    }
}
