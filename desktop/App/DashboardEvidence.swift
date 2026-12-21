import SwiftUI
import TemperCore

extension FactoryDashboard {
    /// acceptanceSection checks a local acceptance bundle and closes the issue
    /// against it. Preview (no --apply) never mutates; apply requires the
    /// expected revision from the preview and re-verifies before transitioning.
    func acceptanceSection() -> some View {
        section("Acceptance bundle") {
            VStack(alignment: .leading, spacing: 8) {
                HStack(spacing: 8) {
                    TextField("bundle path", text: $acceptanceBundlePath)
                        .textFieldStyle(.roundedBorder)
                        .font(.caption.monospaced())
                    Button(acceptanceBusy ? "Checking…" : "Check bundle") { acceptanceCheck() }
                        .disabled(acceptanceBusy || acceptanceBundlePath.trimmingCharacters(in: .whitespaces).isEmpty)
                }
                if let report = acceptanceReport {
                    card {
                        Text(verbatim: "\(report.issue) · evidence \(report.evidenceComplete ? "complete" : "incomplete")")
                            .font(.caption.monospaced()).foregroundStyle(report.evidenceComplete ? Color.secondary : Color.red)
                        if !report.blockers.isEmpty {
                            ForEach(report.blockers, id: \.self) { blocker in
                                Text(verbatim: "blocker: \(blocker)").font(.caption2.monospaced()).foregroundStyle(.red)
                            }
                        }
                    }
                }
                if let note = acceptanceNote {
                    Text(verbatim: note).font(.caption).foregroundStyle(.orange).lineLimit(4)
                }
                HStack(spacing: 8) {
                    Button(closureBusy ? "Closing…" : "Close (preview)") { acceptanceClose(apply: false) }
                        .disabled(closureBusy || acceptanceBundlePath.trimmingCharacters(in: .whitespaces).isEmpty)
                    Button("Close (apply)") { acceptanceClose(apply: true) }
                        .disabled(closureBusy || acceptanceBundlePath.trimmingCharacters(in: .whitespaces).isEmpty || acceptanceReport?.evidenceComplete != true)
                }
                if let report = closureReport {
                    card {
                        Text(verbatim: "\(report.issue) · \(report.state)\(report.doneState.map { " → \($0)" } ?? "")")
                            .font(.caption.monospaced()).foregroundStyle(.secondary)
                        if report.commentPosted {
                            Text("Evidence comment posted and verified.").font(.caption2).foregroundStyle(.secondary)
                        }
                        if !report.blockers.isEmpty {
                            ForEach(report.blockers, id: \.self) { blocker in
                                Text(verbatim: "blocker: \(blocker)").font(.caption2.monospaced()).foregroundStyle(.red)
                            }
                        }
                    }
                }
                if let note = closureNote {
                    Text(verbatim: note).font(.caption).foregroundStyle(.orange).lineLimit(4)
                }
            }
        }
    }

    private func acceptanceCheck() {
        guard let path = temperPath() else {
            acceptanceNote = "The temper CLI was not found."
            return
        }
        let bundle = acceptanceBundlePath.trimmingCharacters(in: .whitespaces)
        guard !bundle.isEmpty else { return }
        acceptanceBusy = true
        acceptanceNote = nil
        Task {
            defer { acceptanceBusy = false }
            let result = await panelRun(path: path, args: ["vcto", "acceptance", "--bundle", bundle], cwd: panelWorkingDirectory)
            let stderr = trimStderr(result.stderr)
            if result.ok, let data = result.stdout, let decoded = try? AcceptanceReport.decode(data) {
                acceptanceReport = decoded
                acceptanceNote = nil
            } else if result.ok {
                acceptanceNote = "Acceptance answered but the output did not decode; check the CLI version."
            } else {
                acceptanceNote = stderr.isEmpty ? "Acceptance did not answer." : stderr
            }
        }
    }

    private func acceptanceClose(apply: Bool) {
        guard let path = temperPath() else {
            closureNote = "The temper CLI was not found."
            return
        }
        let bundle = acceptanceBundlePath.trimmingCharacters(in: .whitespaces)
        let issue = assignIssue.trimmingCharacters(in: .whitespaces)
        let team = assignTeam.trimmingCharacters(in: .whitespaces)
        let owner = assignOwner.trimmingCharacters(in: .whitespaces)
        let repoName = assignRepo
        guard !bundle.isEmpty, !issue.isEmpty, !team.isEmpty, !owner.isEmpty else {
            closureNote = "Choose an issue, team, owner, and bundle path."
            return
        }
        closureBusy = true
        closureNote = nil
        Task {
            defer { closureBusy = false }
            var args = ["vcto", "acceptance", "close", issue,
                        "--linear-team", team,
                        "--owner", owner,
                        "--repo", repoName,
                        "--bundle", bundle]
            if apply {
                args += ["--apply", "--expected-updated-at", closureReport?.expectedUpdatedAt.map { ISO8601DateFormatter().string(from: $0) } ?? ""]
            }
            let result = await panelRun(path: path, args: args)
            let stderr = trimStderr(result.stderr)
            if result.ok, let data = result.stdout, let decoded = try? ClosureReport.decode(data) {
                closureReport = decoded
                closureNote = nil
            } else if result.ok {
                closureNote = "Close answered but the output did not decode; check the CLI version."
            } else {
                closureNote = stderr.isEmpty ? "Close did not answer." : stderr
            }
        }
    }
}
