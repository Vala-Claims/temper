import SwiftUI
import TemperCore

extension FactoryDashboard {
    /// assignSection drives the CLI's own two-step discipline (#84): preview
    /// shows the derived goal + blockers (+ the decider's advisory block in
    /// the raw output), and Apply is only enabled when the preview came
    /// back blocker-free AND the operator supplied the workers fixture and
    /// checkout the launch requires. Refusals render verbatim. Publish and
    /// handoff use the resulting run ID and PR metadata.
    func assignSection() -> some View {
        section("Assign work") {
            VStack(alignment: .leading, spacing: 8) {
                HStack(spacing: 8) {
                    LinearIssuePicker(issues: issueChoices, selection: $assignIssue)
                    Picker("Worker", selection: $assignWorker) {
                        if assignWorker.isEmpty { Text("Choose").tag("") }
                        ForEach(assignWorkers) { worker in
                            Text(verbatim: "\(worker.id) · \(worker.agent)").tag(worker.id)
                        }
                    }
                    .frame(maxWidth: 180)
                    Picker("Model", selection: $assignModel) {
                        if assignModel.isEmpty { Text(modelsForSelectedWorker.isEmpty ? "No models" : "Choose").tag("") }
                        ForEach(modelsForSelectedWorker, id: \.self) { model in
                            Text(verbatim: model).tag(model)
                        }
                    }
                    .disabled(modelsForSelectedWorker.isEmpty)
                    .frame(maxWidth: 280)
                    if cursorAddOnApplies {
                        Toggle("Bill Cursor’s $20 add-on", isOn: $assignCursorAddOnOK)
                            .font(.caption2)
                            .toggleStyle(.checkbox)
                    }
                }
                if cursorAddOnApplies {
                    Text("This Cursor model bills the add-on cap. Temper cannot read that usage. composer and gpt models use the plan quota and do not ask.")
                        .font(.caption2).foregroundStyle(.secondary)
                }
                HStack(spacing: 8) {
                    LinearPartyPicker(title: "Team", parties: linearDirectory?.teams ?? [], selection: $assignTeam)
                    LinearPartyPicker(title: "Assignee", parties: linearDirectory?.members ?? [], selection: $assignOwner)
                    if !assignIssue.isEmpty {
                        Text(verbatim: "job \(assignJobID)").font(.caption2.monospaced()).foregroundStyle(.secondary)
                    }
                }
                issueCards(issueChoices)
                if assignWorkers.isEmpty {
                    Text("The workers inventory could not be read.")
                        .font(.caption).foregroundStyle(.orange)
                }
                HStack(spacing: 8) {
                    Button("Preview assign") { assignRun(apply: false) }
                        .disabled(assignBusy)
                    Button("Apply (launch)") { assignRun(apply: true) }
                        .disabled(!applyEnabled || assignBusy)
                    Text(verbatim: "repo: \(assignRepo)").font(.caption2).foregroundStyle(.secondary)
                }
                if assignBusy {
                    Text("Running assign…").font(.caption).foregroundStyle(.secondary)
                }
                if resolvedAssignCheckout.isEmpty {
                    Text("Apply needs a checkout for \(assignRepo). Add the path in Settings.")
                        .font(.caption).foregroundStyle(.orange)
                } else {
                    Text(verbatim: "checkout: \(resolvedAssignCheckout)")
                        .font(.caption2.monospaced()).foregroundStyle(.secondary).lineLimit(1)
                }
                if let issueChoicesNote {
                    Text(verbatim: issueChoicesNote).font(.caption).foregroundStyle(.orange).lineLimit(3)
                }
                if let note = assignNote {
                    Text(verbatim: note).font(.caption).foregroundStyle(.orange).lineLimit(12).textSelection(.enabled)
                }
                if let assignLog {
                    Text(verbatim: assignLog)
                        .font(.caption2.monospaced())
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                        .lineLimit(20)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                if let result = assignResult {
                    if result.preview.blockers.isEmpty {
                        Text(verbatim: "blocker-free · goal: \(result.preview.goal)")
                            .font(.caption.monospaced()).lineLimit(4).foregroundStyle(.secondary)
                    } else {
                        ForEach(result.preview.blockers, id: \.self) { blocker in
                            Text(verbatim: "blocker: \(blocker)")
                                .font(.caption.monospaced()).foregroundStyle(.red)
                        }
                    }
                    if let runID = result.launch?.runId {
                        HStack(spacing: 8) {
                            Text(verbatim: "run \(runID) (\(result.launch?.state ?? "unknown"))")
                                .font(.caption.monospaced()).foregroundStyle(.secondary)
                        }
                        publishControls(runID: runID, defaultTitle: result.preview.goal)
                    }
                }
                Divider()
                HStack(spacing: 8) {
                    Text("After the PR opens —").font(.caption).foregroundStyle(.secondary)
                    TextField("PR number", text: $handoffPR).textFieldStyle(.roundedBorder)
                        .font(.caption.monospaced()).frame(width: 80)
                    TextField("full head SHA", text: $handoffHead).textFieldStyle(.roundedBorder)
                        .font(.caption.monospaced()).frame(width: 220)
                    Button("Preview handoff") { handoffRun(apply: false) }
                        .disabled(handoffPR.isEmpty || handoffHead.isEmpty)
                    Button("Apply handoff") { handoffRun(apply: true) }
                        .disabled(handoffPreview == nil)
                }
                if let hOut = handoffPreview {
                    Text(verbatim: "handoff state: \(hOut.state) · \(hOut.url ?? prLinkFallback(hOut))")
                        .font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(2)
                }
                if let note = handoffNote {
                    Text(verbatim: note).font(.caption2.monospaced())
                        .foregroundStyle(note.lowercased().contains("linked") ? Color.secondary : Color.red)
                        .lineLimit(4)
                }
                Text("Apply launches a real worker against the checkout. Stale-revision refusals and gate refusals render verbatim — re-preview exactly like the CLI.")
                    .font(.caption2).foregroundStyle(.secondary)
            }
        }
        .task { rememberAssignCheckout() }
        .onChange(of: assignWorker) { _, newValue in
            let agent = assignWorkers.first { $0.id == newValue }?.agent ?? ""
            assignModel = AssignModelCatalog.defaultModel(forAgent: agent)
            if !AssignModelCatalog.cursorBillsAddOn(agent: agent, model: assignModel) {
                assignCursorAddOnOK = false
            }
        }
        .onChange(of: assignModel) { _, newValue in
            let agent = assignWorkers.first { $0.id == assignWorker }?.agent ?? ""
            if !AssignModelCatalog.cursorBillsAddOn(agent: agent, model: newValue) {
                assignCursorAddOnOK = false
            }
        }
    }

    private var assignWorkers: [InventoryWorker] {
        WorkersInventory.ensureDefault()
        let path = DashboardPreferences.workersInventoryPath.trimmingCharacters(in: .whitespacesAndNewlines)
        if !path.isEmpty, let data = try? Data(contentsOf: URL(fileURLWithPath: path)),
           let rows = try? WorkerInventoryFile.load(from: data), !rows.isEmpty {
            return rows
        }
        return (snapshot?.workers ?? []).map { InventoryWorker(id: $0.id, agent: $0.agent, provider: $0.provider) }
    }

    private var modelsForSelectedWorker: [String] {
        let agent = assignWorkers.first { $0.id == assignWorker }?.agent ?? ""
        return AssignModelCatalog.models(forAgent: agent)
    }

    private var cursorAddOnApplies: Bool {
        let agent = assignWorkers.first { $0.id == assignWorker }?.agent ?? ""
        return AssignModelCatalog.cursorBillsAddOn(agent: agent, model: assignModel)
    }

    /// Stable dispatch key for this issue. Re-applying the same issue reuses it.
    private var assignJobID: String {
        "assign-" + assignIssue.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// Checkout for the selected repo, read when the button is drawn.
    /// The old one-shot capture stayed empty, which left Apply disabled
    /// with no explanation and no CLI process.
    private var resolvedAssignCheckout: String {
        let matched = DashboardPreferences.checkoutPath(matching: assignRepo)
            .trimmingCharacters(in: .whitespacesAndNewlines)
        if !matched.isEmpty { return matched }
        return assignCheckout.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private func rememberAssignCheckout() {
        let path = resolvedAssignCheckout
        if !path.isEmpty { assignCheckout = path }
    }

    private var applyEnabled: Bool {
        guard let result = assignResult, result.preview.blockers.isEmpty else { return false }
        let inventory = DashboardPreferences.workersInventoryPath.trimmingCharacters(in: .whitespacesAndNewlines)
        return !inventory.isEmpty
            && !resolvedAssignCheckout.isEmpty
            && !assignIssue.trimmingCharacters(in: .whitespaces).isEmpty
            && !assignWorker.isEmpty
            && !assignModel.isEmpty
    }

    private func refuseAssign(_ message: String, args: [String]) {
        assignNote = message
        let record = DashboardLog.record(at: .now, args: args, exitCode: nil, stdout: "", stderr: message)
        DashboardLogStore.append(record)
        assignLog = record
    }

    private func assignRun(apply: Bool) {
        let issue = assignIssue.trimmingCharacters(in: .whitespaces)
        var args = ["vcto", "assign", issue,
                    "--linear-team", assignTeam.trimmingCharacters(in: .whitespaces),
                    "--owner", assignOwner.trimmingCharacters(in: .whitespaces),
                    "--repo", assignRepo,
                    "--worker", assignWorker,
                    "--model", assignModel,
                    "--job", assignJobID]
        guard let path = temperPath() else {
            refuseAssign("The temper CLI was not found.", args: args)
            return
        }
        let inventory = DashboardPreferences.workersInventoryPath.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !assignWorker.isEmpty, !assignModel.isEmpty else {
            refuseAssign("Choose a worker and a model.", args: args)
            return
        }
        rememberAssignCheckout()
        let checkout = resolvedAssignCheckout
        WorkersInventory.pinRequest(repo: assignRepo)
        if apply {
            guard !inventory.isEmpty else {
                refuseAssign("Set the workers inventory in Settings before launching.", args: args)
                return
            }
            guard !checkout.isEmpty else {
                refuseAssign("No checkout for \(assignRepo). Add the path in Settings.", args: args)
                return
            }
            let revision = assignResult?.expectedUpdatedAtRaw ?? ""
            guard !revision.isEmpty else {
                refuseAssign("Preview assign first so the launch can pin the issue revision.", args: args)
                return
            }
            args += ["--apply", "--workers", inventory,
                     "--checkout", checkout,
                     "--expected-updated-at", revision]
            if cursorAddOnApplies && assignCursorAddOnOK { args += ["--cursor-add-on-ok"] }
        }
        assignBusy = true
        assignNote = nil
        Task {
            defer { assignBusy = false }
            let result = await panelRun(path: path, args: args)
            assignLog = result.log
            let stderr = trimStderr(result.stderr)
            let stdoutText = String(data: result.stdout ?? Data(), encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            if result.ok, let data = result.stdout, let decoded = try? AssignOutcome.decode(data) {
                assignResult = decoded
                if let runID = decoded.launch?.runId {
                    publishRunID = runID
                    if publishTitle.isEmpty {
                        publishTitle = String(decoded.preview.goal.prefix(120))
                    }
                }
                assignNote = nil
            } else if result.ok {
                assignNote = "assign answered but the output did not decode; check the CLI version."
            } else {
                if let data = result.stdout, let decoded = try? AssignOutcome.decode(data) {
                    assignResult = decoded
                }
                let combined = [stderr, stdoutText].filter { !$0.isEmpty }.joined(separator: "\n")
                assignNote = combined.isEmpty ? "assign did not answer." : combined
            }
        }
    }

    @ViewBuilder
    private func publishControls(runID: String, defaultTitle: String) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("Publish run").font(.caption.bold()).foregroundStyle(.secondary)
            HStack(spacing: 8) {
                Text(verbatim: runID).font(.caption.monospaced()).foregroundStyle(.secondary)
                TextField("PR title", text: $publishTitle)
                    .textFieldStyle(.roundedBorder)
                    .font(.caption.monospaced())
                    .frame(maxWidth: 280)
                TextField("base", text: $publishBase)
                    .textFieldStyle(.roundedBorder)
                    .font(.caption.monospaced())
                    .frame(width: 80)
                Toggle("draft", isOn: $publishDraft).font(.caption2).toggleStyle(.checkbox)
            }
            .onAppear {
                if publishTitle.isEmpty { publishTitle = String(defaultTitle.prefix(120)) }
            }
            HStack(spacing: 8) {
                Button("Publish PR") { publishRun(runID: runID) }
                    .disabled(publishBusy || runID.isEmpty || publishTitle.isEmpty || assignCheckout.isEmpty)
                Button("Copy CLI") { copyPublishCommand(runID) }
                    .buttonStyle(.bordered).controlSize(.small)
            }
            if publishBusy {
                Text("Publishing (commit, push, open PR)…").font(.caption).foregroundStyle(.secondary)
            }
            if let note = publishNote {
                Text(verbatim: note).font(.caption).foregroundStyle(.red).lineLimit(4)
            }
            if let published = publishResult {
                Text(verbatim: "PR #\(published.pr) · \(published.head.prefix(12))… · \(published.url ?? published.branch)")
                    .font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(2)
            }
            Text("Requires a completed run in the checkout. Prefills handoff below on success — run handoff before merge.")
                .font(.caption2).foregroundStyle(.secondary)
        }
        .padding(.top, 4)
    }

    private func publishRun(runID: String) {
        guard let path = temperPath() else {
            publishNote = "The temper CLI was not found."
            return
        }
        let issue = assignIssue.trimmingCharacters(in: .whitespaces)
        let checkout = assignCheckout.trimmingCharacters(in: .whitespaces)
        guard !issue.isEmpty, !checkout.isEmpty else {
            publishNote = "Issue and checkout path are required."
            return
        }
        publishBusy = true
        publishNote = nil
        var args = [
            "vcto", "publish",
            "--run-id", runID,
            "--title", publishTitle.trimmingCharacters(in: .whitespaces),
            "--base", publishBase.trimmingCharacters(in: .whitespaces),
            "--issue", issue,
            "--checkout", checkout,
        ]
        if publishDraft { args.append("--draft") }
        Task {
            defer { publishBusy = false }
            let result = await panelRun(path: path, args: args, cwd: checkout)
            let stderr = trimStderr(result.stderr)
            if result.ok, let data = result.stdout, let decoded = try? PublishOutcome.decode(data) {
                publishResult = decoded
                handoffPR = "\(decoded.pr)"
                handoffHead = decoded.head
                publishNote = nil
                syncNow()
            } else {
                publishNote = stderr.isEmpty ? "Publish did not complete." : stderr
                publishResult = nil
            }
        }
    }

    private func copyPublishCommand(_ runID: String) {
        let checkout = assignCheckout.trimmingCharacters(in: .whitespaces)
        let title = publishTitle.isEmpty
            ? String((assignResult?.preview.goal ?? "").prefix(80))
            : publishTitle
        let draftFlag = publishDraft ? " --draft" : ""
        let cmd = "temper vcto publish --run-id \(runID) --issue \(assignIssue.trimmingCharacters(in: .whitespaces)) --title \"\(title)\" --base \(publishBase) --checkout \(checkout)\(draftFlag)"
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(cmd, forType: .string)
        publishNote = nil
    }

    private func handoffRun(apply: Bool) {
        guard let path = temperPath() else {
            handoffNote = "The temper CLI was not found."
            return
        }
        let issue = assignIssue.trimmingCharacters(in: .whitespaces)
        guard !issue.isEmpty else {
            handoffNote = "Handoff needs the issue in the assign form above."
            return
        }
        var args = ["vcto", "handoff", issue,
                    "--linear-team", assignTeam.trimmingCharacters(in: .whitespaces),
                    "--owner", assignOwner.trimmingCharacters(in: .whitespaces),
                    "--repo", assignRepo,
                    "--pr", handoffPR.trimmingCharacters(in: .whitespaces),
                    "--head", handoffHead.trimmingCharacters(in: .whitespaces)]
        if apply {
            args += ["--apply", "--expected-updated-at", handoffPreview?.expectedUpdatedAtRaw ?? ""]
        }
        Task {
            let result = await panelRun(path: path, args: args)
            let stderr = trimStderr(result.stderr)
            if result.ok, let data = result.stdout, let decoded = try? HandoffOutcome.decode(data) {
                handoffPreview = decoded
                handoffNote = apply ? "handoff state: \(decoded.state)" : nil
            } else {
                handoffNote = stderr.isEmpty ? "handoff did not answer." : stderr
                if apply { handoffPreview = nil }
            }
        }
    }

    private func prLinkFallback(_ h: HandoffOutcome) -> String {
        "PR \(h.pr) · \(assignRepo)"
    }
}
