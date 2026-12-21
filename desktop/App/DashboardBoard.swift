import SwiftUI
import TemperCore

extension FactoryDashboard {
    /// Linear-style board: one column per factory stage, one card per
    /// ticket. A card is the unit of control — tapping it opens the ticket
    /// sheet with its linked PR, head, and the guarded actions.
    func boardSection(_ data: Snapshot) -> some View {
        let columns: [(title: String, issues: [Snapshot.Issue])] = [
            ("In progress", data.issues(data.inProgress, in: repo)),
            ("In review", data.issues(data.inReview, in: repo)),
        ]
        return section("Board") {
            HStack(alignment: .top, spacing: 12) {
                ForEach(columns, id: \.title) { column in
                    VStack(alignment: .leading, spacing: 8) {
                        HStack(spacing: 6) {
                            Text(verbatim: column.title).font(.caption.bold())
                            Text(verbatim: "\(column.issues.count)").font(.caption.monospaced()).foregroundStyle(.secondary)
                        }
                        if column.issues.isEmpty {
                            Text("none").font(.caption).foregroundStyle(.secondary)
                        }
                        ForEach(column.issues) { issue in
                            ticketCard(issue, snapshot: data)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                VStack(alignment: .leading, spacing: 8) {
                    HStack(spacing: 6) {
                        Text("Done · 24h").font(.caption.bold())
                        Text(verbatim: "\(data.completedLast24h)").font(.caption.monospaced()).foregroundStyle(.secondary)
                    }
                    Text(verbatim: "evidence-backed closure")
                        .font(.caption2).foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
    }

    private func ticketCard(_ issue: Snapshot.Issue, snapshot: Snapshot) -> some View {
        let link = snapshot.candidateLinks?.first { $0.issueId == issue.id }
        return TicketCardView(
            identifier: snapshot.identifier(for: issue) ?? issue.id,
            title: issue.title,
            priority: issue.priorityName,
            prNumber: link?.number,
            prLink: link?.number.flatMap { prURL(repo: link?.repo, number: $0) },
            label: issue.labels?.first?.label,
            updated: issue.stateChangedAt.formatted(date: .omitted, time: .shortened),
            onOpen: { selectedIssue = issue }
        )
    }

    private func prURL(repo: String?, number: Int) -> URL? {
        guard let repo, number > 0, repo.wholeMatch(of: /[A-Za-z0-9-]+\/[A-Za-z0-9_.-]+/) != nil else { return nil }
        return URL(string: "https://github.com/\(repo)/pull/\(number)")
    }


    /// The full ticket view: every field the snapshot carries for this
    /// ticket — identity, metadata, blockers, linked PR (with head), the
    /// agent sessions that touched it, and the guarded actions. Close
    /// returns to the board.
    func ticketDetail(_ issue: Snapshot.Issue, snapshot: Snapshot) -> some View {
        let link = snapshot.candidateLinks?.first { $0.issueId == issue.id }
        let pr = snapshot.openPrs.first { $0.number == link?.number && $0.repo.caseInsensitiveCompare(link?.repo ?? "") == .orderedSame }
        let sessions = (snapshot.externalSessions ?? []).filter { session in
            guard let repo = link?.repo else { return true }
            let haystack = ((session.workspace ?? "") + " " + (session.label ?? "")).lowercased()
            return haystack.contains(repo.lowercased())
        }
        return VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text(verbatim: snapshot.identifier(for: issue) ?? issue.id)
                    .font(.title3.bold().monospaced())
                Spacer()
                Button("Close") { selectedIssue = nil }
            }
            Text(verbatim: issue.title).font(.body)
            Divider()
            Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 6) {
                detailRow("State", issue.metadataLine(identifier: nil))
                detailRow("Updated", issue.stateChangedAt.formatted(date: .numeric, time: .shortened))
                if let blockers = issue.blockers, !blockers.isEmpty {
                    detailRow("Blocked by", blockers.joined(separator: ", "))
                }
                if let link {
                    detailRow("Repository", link.repo)
                    if let number = link.number {
                        detailRow("Pull request", "#\(number)" + (link.head.map { " · head \($0)" } ?? ""))
                    }
                }
            }
            if !sessions.isEmpty {
                Divider()
                VStack(alignment: .leading, spacing: 4) {
                    Text("Agent sessions").font(.caption.bold()).foregroundStyle(.secondary)
                    ForEach(sessions) { session in
                        Text(verbatim: "\(session.agent) · \(session.sessionID ?? session.label ?? session.workspace ?? "session")")
                            .font(.caption.monospaced()).foregroundStyle(.secondary)
                    }
                }
            }
            Divider()
            VStack(alignment: .leading, spacing: 8) {
                Text("Actions").font(.caption.bold())
                if let pr {
                    HStack(spacing: 8) {
                        Button("Request review") { reviewAction(.remind, pr) }
                        if pr.state == "draft" {
                            Button("Ready for review") { reviewAction(.ready, pr) }
                        }
                        Button("Merge (gated)") { reviewAction(.merge, pr) }
                    }
                    .buttonStyle(.bordered).controlSize(.small)
                    .disabled(reviewBusy)
                    if let url = pr.url {
                        Link("Open #\(pr.number) on GitHub", destination: url).font(.caption)
                    }
                } else {
                    Text("No linked pull request yet: dispatch or publish first.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                if let note = reviewNotes[pr.map { prKey($0) } ?? issue.id] {
                    Text(verbatim: note).font(.caption2.monospaced()).foregroundStyle(.secondary)
                }
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(.quaternary, in: RoundedRectangle(cornerRadius: 9))
    }

    private func detailRow(_ label: String, _ value: String) -> some View {
        GridRow {
            Text(verbatim: label).font(.caption.bold()).foregroundStyle(.secondary)
            Text(verbatim: value).font(.caption)
        }
    }

    /// The one-pass review-and-merge sweep over every open PR, shown on
    /// the Board tab under the columns.
    func schedulePassSection() -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                Button(scheduleBusy ? "Scheduling…" : "Schedule pass (preview)") { schedulePass(apply: false) }
                    .disabled(scheduleBusy)
                Button("Schedule pass (apply)") { schedulePass(apply: true) }
                    .disabled(scheduleBusy)
            }
            if let note = scheduleNote {
                Text(verbatim: note).font(.caption).foregroundStyle(.orange).lineLimit(4)
            }
            if let report = scheduleReport {
                Text(verbatim: "\(report.repo) · \(report.mode)").font(.caption.monospaced()).foregroundStyle(.secondary)
                ForEach(report.prs) { pr in
                    Text(verbatim: "#\(pr.number) \(pr.action)\(pr.state.map { " · \($0)" } ?? "")\(pr.error.map { " · \($0)" } ?? "")")
                        .font(.caption2.monospaced()).foregroundStyle(.secondary)
                }
            }
        }
        .padding(.top, 4)
    }

    /// schedulePass runs `temper vcto schedule` (preview by default, apply with
    /// --apply) over the selected repo and decodes the per-PR report.
    private func schedulePass(apply: Bool) {
        guard let path = temperPath() else {
            scheduleNote = "The temper CLI was not found."
            return
        }
        let repoName = repo ?? snapshot?.activeRepo ?? ""
        guard !repoName.isEmpty else {
            scheduleNote = "Select a repository first."
            return
        }
        scheduleBusy = true
        scheduleNote = nil
        Task {
            defer { scheduleBusy = false }
            var args = ["vcto", "schedule", "--repo", repoName]
            if apply {
                let channel = DashboardPreferences.reviewChannel.trimmingCharacters(in: .whitespaces)
                let reviewer = DashboardPreferences.reviewReviewer.trimmingCharacters(in: .whitespaces)
                guard !channel.isEmpty, !reviewer.isEmpty else {
                    scheduleNote = "Set the Slack channel and reviewer in Settings."
                    return
                }
                args += ["--apply", "--channel", channel, "--reviewer", reviewer]
            }
            let result = await panelRun(path: path, args: args)
            let stderr = trimStderr(result.stderr)
            if result.ok, let data = result.stdout, let decoded = try? ScheduleReport.decode(data) {
                scheduleReport = decoded
                scheduleNote = nil
            } else if result.ok {
                scheduleNote = "Schedule answered but the output did not decode; check the CLI version."
            } else {
                scheduleNote = stderr.isEmpty ? "Schedule did not answer." : stderr
            }
        }
    }

    /// The per-PR review controls shell the exact guarded CLI (#83): remind
    /// requests or escalates one review (durable dedup in the ledger), merge
    /// runs the protected gate at the pinned head when a candidate link
    /// carries it — otherwise the gate uses the live head, stated in the
    /// output. Refusals render verbatim; the panel cannot bypass anything.
    private enum ReviewActionKind { case remind, merge, override, ready }

    private func prKey(_ pr: Snapshot.PullRequest) -> String { "\(pr.repo)#\(pr.number)" }

    private func reviewAction(_ kind: ReviewActionKind, _ pr: Snapshot.PullRequest) {
        guard let path = temperPath() else {
            reviewNotes[prKey(pr)] = "The temper CLI was not found."
            return
        }
        let key = prKey(pr)
        var args: [String]
        switch kind {
        case .remind:
            let channel = DashboardPreferences.reviewChannel.trimmingCharacters(in: .whitespaces)
            let reviewer = DashboardPreferences.reviewReviewer.trimmingCharacters(in: .whitespaces)
            guard !channel.isEmpty, !reviewer.isEmpty else {
                reviewNotes[key] = "Set the Slack channel and reviewer in Settings. Review requests need a named independent reviewer."
                return
            }
            args = ["vcto", "review", "remind", "--pr", "\(pr.number)", "--repo", pr.repo, "--channel", channel, "--reviewer", reviewer, "--apply"]
        case .merge:
            args = ["vcto", "review", "merge", "--pr", "\(pr.number)", "--repo", pr.repo, "--apply"]
            if let head = snapshot?.candidateLinks?.first(where: { $0.repo == pr.repo && $0.number == pr.number })?.head, !head.isEmpty {
                args += ["--head", head]
            } else {
                reviewNotes[key] = "Head not pinned by a candidate link on this PR; the gate verifies the live head. Approving an exact head keeps stale merges impossible."
            }
        case .override:
            // Two presses by design: without --confirm the command previews
            // the gate + refusal; only after the operator states a reason
            // AND checks the confirmation does the audited bypass run.
            let reason = DashboardPreferences.overrideReason.trimmingCharacters(in: .whitespaces)
            guard let head = snapshot?.candidateLinks?.first(where: { $0.repo == pr.repo && $0.number == pr.number })?.head, !head.isEmpty else {
                reviewNotes[key] = "Override follows an exact head; pin this PR via a candidate link (run sync so the head is in the snapshot) or use the CLI with --head."
                return
            }
            args = ["vcto", "review", "override", "--pr", "\(pr.number)", "--repo", pr.repo, "--head", head, "--reason", reason]
            if DashboardPreferences.overrideConfirmed {
                guard !reason.isEmpty else {
                    reviewNotes[key] = "State the reason first — an audited bypass records why."
                    return
                }
                args += ["--confirm"]
            }
        case .ready:
            // Ready runs the run-PR CLI path with the checkout as cwd (no
            // --db: temper pr speaks gh in the repo, not the VCTO ledger).
            // The forge call is idempotent and read-back verified; non-draft
            // PRs answer with their state instead of erroring.
            reviewBusy = true
            let number = pr.number
            let checkout = DashboardPreferences.checkoutPath(matching: pr.repo).trimmingCharacters(in: .whitespacesAndNewlines)
            Task {
                defer { reviewBusy = false }
                guard !checkout.isEmpty else {
                    reviewNotes[key] = "Set the checkout path in Settings — ready runs inside the repo that owns the PR."
                    workReload()
                    return
                }
                let result = await panelRun(path: path, args: ["pr", "ready", "--pr", "\(number)", "--apply"], cwd: checkout)
                let output = String(data: result.stdout ?? Data(), encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                let stderr = trimStderr(result.stderr)
                if result.ok {
                    reviewNotes[key] = output.isEmpty ? "ready." : output
                } else {
                    reviewNotes[key] = stderr.isEmpty ? "did not answer." : stderr
                }
                workReload()
            }
            return
        }
        reviewBusy = true
        Task {
            defer { reviewBusy = false }
            let result = await panelRun(path: path, args: args)
            let output = String(data: result.stdout ?? Data(), encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let stderr = trimStderr(result.stderr)
            if result.ok {
                reviewNotes[key] = output.isEmpty ? "done." : output
            } else {
                reviewNotes[key] = stderr.isEmpty ? "did not answer." : stderr
            }
            workReload()
        }
    }
}

/// One board card: identity, title, priority/PR/label badges, and the
/// last state change. Hover lifts the background; right-click exposes the
/// same actions as the tap.
private struct TicketCardView: View {
    let identifier: String
    let title: String
    let priority: String?
    let prNumber: Int?
    let prLink: URL?
    let label: String?
    let updated: String
    let onOpen: () -> Void

    @State private var isHovered = false

    var body: some View {
        Button(action: onOpen) {
            VStack(alignment: .leading, spacing: 5) {
                Text(verbatim: identifier)
                    .font(.caption.monospaced()).foregroundStyle(.secondary)
                Text(verbatim: title).font(.callout).lineLimit(3)
                HStack(spacing: 6) {
                    if let priority, !priority.isEmpty {
                        cardBadge(priority)
                    }
                    if let prNumber, let prLink {
                        Link("PR #\(prNumber)", destination: prLink)
                            .font(.caption2.monospaced())
                    }
                    if let label {
                        cardBadge(label)
                    }
                }
                Text(verbatim: "Updated \(updated)")
                    .font(.caption2).foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(10)
            .background(isHovered ? Color.accentColor.opacity(0.14) : Color.clear, in: RoundedRectangle(cornerRadius: 8))
            .background(.quaternary, in: RoundedRectangle(cornerRadius: 8))
        }
        .buttonStyle(.plain)
        .onHover { hovering in isHovered = hovering }
        .contextMenu {
            Button("Open Ticket", action: onOpen)
            if let prLink {
                Link("Open PR #\(prNumber ?? 0)", destination: prLink)
            }
        }
    }

    private func cardBadge(_ text: String) -> some View {
        Text(verbatim: text).font(.caption2.monospaced())
            .padding(.horizontal, 6).padding(.vertical, 2)
            .background(.quaternary, in: Capsule())
    }
}
