import SwiftUI
import TemperCore

extension FactoryDashboard {
    /// triageSection previews or applies Linear routing for one issue — same
    /// two-step discipline as assign (preview, then --apply with expected ts).
    func triageSection() -> some View {
        section("Triage issue") {
            VStack(alignment: .leading, spacing: 8) {
                HStack(spacing: 8) {
                    LinearIssuePicker(issues: issueChoices, selection: $assignIssue, initialState: "triage")
                    LinearPartyPicker(title: "Team", parties: linearDirectory?.teams ?? [], selection: $assignTeam)
                    LinearPartyPicker(title: "Assignee", parties: linearDirectory?.members ?? [], selection: $assignOwner)
                    Toggle("decider", isOn: $triageDecider).font(.caption2).toggleStyle(.checkbox)
                }
                issueCards(issueChoices, state: "triage")
                HStack(spacing: 8) {
                    Button("Preview triage") { triageRun(apply: false) }
                        .disabled(triageBusy)
                    Button("Apply triage") { triageRun(apply: true) }
                        .disabled(triageBusy || triageApplyDisabled)
                    Text(verbatim: "repo: \(assignRepo)").font(.caption2).foregroundStyle(.secondary)
                }
                if let note = triageNote {
                    Text(verbatim: note).font(.caption).foregroundStyle(.orange).lineLimit(4)
                }
                if let result = triageResult {
                    if result.blockers.isEmpty {
                        Text(verbatim: "blocker-free · priority \(result.priority) · \(result.todoState ?? "Todo")")
                            .font(.caption.monospaced()).foregroundStyle(.secondary)
                    } else {
                        ForEach(result.blockers, id: \.self) { blocker in
                            Text(verbatim: "blocker: \(blocker)").font(.caption.monospaced()).foregroundStyle(.red)
                        }
                    }
                    if result.applied == true {
                        Text("Applied to Linear.").font(.caption).foregroundStyle(.secondary)
                    }
                }
                if let issueChoicesNote {
                    Text(verbatim: issueChoicesNote).font(.caption).foregroundStyle(.orange).lineLimit(3)
                }
                if let linearDirectoryNote {
                    Text(verbatim: linearDirectoryNote).font(.caption).foregroundStyle(.orange).lineLimit(3)
                }
                Text("Routes one issue in Linear (urgent, assignee, todo, cycle). Does not launch an agent.")
                    .font(.caption2).foregroundStyle(.secondary)
            }
        }
        .task(id: issueCatalogKey) {
            prefillLinearDefaults()
            let loaded = await loadLinearDirectory()
            linearDirectory = loaded.directory
            linearDirectoryNote = loaded.note
            await reloadIssueChoices()
        }
    }

    private var triageApplyDisabled: Bool {
        guard let result = triageResult, result.blockers.isEmpty, result.applied != true else { return true }
        return assignIssue.trimmingCharacters(in: .whitespaces).isEmpty
    }

    private var issueCatalogKey: String {
        guard let snapshot else { return "" }
        let repos = snapshot.enrolledRepos ?? snapshot.repositories
        let teams = resolvedEnrolledTeams(for: snapshot)
        return (repos + teams).joined(separator: "\n")
    }

    func reloadIssueChoices() async {
        guard let path = temperPath(), let snapshot else {
            issueChoicesNote = "Sync once to load issue titles."
            return
        }
        let repos = snapshot.enrolledRepos ?? snapshot.repositories
        let teams = resolvedEnrolledTeams(for: snapshot)
        guard !repos.isEmpty, !teams.isEmpty else {
            issueChoicesNote = "Sync once to load issue titles."
            return
        }
        var args = ["vcto", "issues"]
        for repoName in repos { args += ["--repo", repoName] }
        for team in teams { args += ["--linear-team", team] }
        let result = await panelRun(path: path, args: args)
        guard result.ok, let data = result.stdout, let decoded = try? JSONDecoder().decode([LinearIssueChoice].self, from: data) else {
            let stderr = trimStderr(result.stderr)
            issueChoicesNote = stderr.isEmpty ? "Issue titles did not load." : stderr
            return
        }
        issueChoices = decoded
        issueChoicesNote = decoded.isEmpty ? "The last sync has no open issues." : nil
    }

    private func prefillLinearDefaults() {
        if assignTeam.isEmpty {
            if !DashboardPreferences.defaultLinearTeam.isEmpty {
                assignTeam = DashboardPreferences.defaultLinearTeam
            } else if let team = snapshot?.enrolledTeams?.first {
                assignTeam = team
            }
        }
        if assignOwner.isEmpty, !DashboardPreferences.defaultOwner.isEmpty {
            assignOwner = DashboardPreferences.defaultOwner
        }
    }

    private func triageRun(apply: Bool) {
        guard let path = temperPath() else {
            triageNote = "The temper CLI was not found."
            return
        }
        let issue = assignIssue.trimmingCharacters(in: .whitespaces)
        let team = assignTeam.trimmingCharacters(in: .whitespaces)
        let owner = assignOwner.trimmingCharacters(in: .whitespaces)
        guard !issue.isEmpty, !team.isEmpty, !owner.isEmpty else {
            triageNote = "Choose an issue, a team, and an assignee."
            return
        }
        var args = [
            "vcto", "triage", issue,
            "--linear-team", team,
            "--owner", owner,
            "--repo", assignRepo,
        ]
        if triageDecider {
            args += ["--decider"]
            let candidates = snapshot?.enrolledRepos ?? snapshot?.repositories ?? [assignRepo]
            if !candidates.isEmpty {
                args += ["--repositories", candidates.joined(separator: ",")]
            }
        }
        if apply {
            args += ["--apply", "--expected-updated-at", triageResult?.expectedUpdatedAtRaw ?? ""]
        }
        triageBusy = true
        triageNote = nil
        Task {
            defer { triageBusy = false }
            let result = await panelRun(path: path, args: args)
            let stderr = trimStderr(result.stderr)
            if result.ok, let data = result.stdout, let decoded = try? TriageOutcome.decode(data) {
                triageResult = decoded
                triageNote = nil
            } else if result.ok {
                triageNote = "Triage answered but the output did not decode; check the CLI version."
                if apply { triageResult = nil }
            } else {
                triageNote = stderr.isEmpty ? "Triage did not answer." : stderr
                if apply { triageResult = nil }
            }
        }
    }
}
