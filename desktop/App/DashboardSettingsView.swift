import AppKit
import SwiftUI
import TemperCore

/// Checkout path and home-store paths for CLI panels that need a git tree.
struct DashboardSettingsView: View {
    @Environment(\.dismiss) private var dismiss
    @State private var repos: [MonitoredRepository] = DashboardPreferences.monitoredRepositories
    @State private var newRepoName = ""
    @State private var newRepoPath = ""
    @State private var repoNote: String?
    @State private var linearProfile: String = DashboardPreferences.linearProfile
    @State private var linearTeam: String = DashboardPreferences.defaultLinearTeam
    @State private var linearOwner: String = DashboardPreferences.defaultOwner
    @State private var workersInventory: String = DashboardPreferences.workersInventoryPath
    @State private var reviewChannel: String = DashboardPreferences.reviewChannel
    @State private var reviewReviewer: String = DashboardPreferences.reviewReviewer
    @State private var overrideReason: String = DashboardPreferences.overrideReason
    @State private var overrideConfirmed: Bool = DashboardPreferences.overrideConfirmed
    @State private var linearDirectory: LinearDirectory?
    @State private var linearDirectoryNote: String?
    @State private var remoteVCTOBaseURL: String = DashboardPreferences.remoteVCTOBaseURL ?? ""
    @State private var askModel: String = DashboardPreferences.askModel
    @State private var ollamaModels: [String] = []
    @State private var ollamaNote: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Dashboard settings").font(.title2.bold())
            VStack(alignment: .leading, spacing: 6) {
                Text("Linear OAuth profile").font(.headline)
                TextField("work", text: $linearProfile)
                    .textFieldStyle(.roundedBorder)
                    .font(.body.monospaced())
                Text("Used for Linear sync, directory, triage, assignment, handoff, closure and conductor passes.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            VStack(alignment: .leading, spacing: 6) {
                Text("Default Linear team").font(.headline)
                LinearPartyPicker(title: "Team", parties: linearDirectory?.teams ?? [], selection: $linearTeam)
                Text("Enrolled on sync. The menu shows the team name.")
                    .font(.caption).foregroundStyle(.secondary)
                Text("Default assignee").font(.headline)
                LinearPartyPicker(title: "Assignee", parties: linearDirectory?.members ?? [], selection: $linearOwner)
                Text("Prefills triage and assign.")
                    .font(.caption).foregroundStyle(.secondary)
                if let linearDirectoryNote {
                    Text(verbatim: linearDirectoryNote).font(.caption).foregroundStyle(.orange)
                }
            }
            VStack(alignment: .leading, spacing: 8) {
                Text("Repositories").font(.headline)
                if repos.isEmpty {
                    Text("No repositories yet.").font(.caption).foregroundStyle(.secondary)
                }
                ForEach(repos) { repo in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: repo.name).font(.body.bold())
                            Text(verbatim: repo.path).font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                        }
                        Spacer(minLength: 8)
                        Button("Remove") {
                            repos.removeAll { $0.id == repo.id }
                        }
                    }
                }
                HStack(spacing: 8) {
                    TextField("owner/repo", text: $newRepoName)
                        .textFieldStyle(.roundedBorder)
                    TextField("Local checkout", text: $newRepoPath)
                        .textFieldStyle(.roundedBorder)
                    Button("Browse…") { browseCheckout() }
                    Button("Add") { addRepository() }
                }
                Text("Sync now watches this list. The path is that repository’s checkout, used for occupancy, assign, and review.")
                    .font(.caption).foregroundStyle(.secondary)
                if let repoNote {
                    Text(verbatim: repoNote).font(.caption).foregroundStyle(.orange)
                }
            }
            VStack(alignment: .leading, spacing: 6) {
                Text("Review").font(.headline)
                TextField("Slack channel ID", text: $reviewChannel)
                    .textFieldStyle(.roundedBorder)
                    .font(.body.monospaced())
                TextField("Slack reviewer user ID", text: $reviewReviewer)
                    .textFieldStyle(.roundedBorder)
                    .font(.body.monospaced())
                TextField("Override reason", text: $overrideReason)
                    .textFieldStyle(.roundedBorder)
                    .font(.body.monospaced())
                Toggle("Confirmed", isOn: $overrideConfirmed)
                    .toggleStyle(.checkbox)
                Text("Request/escalate review uses the channel and reviewer. Override previews the refusal. A checked Confirmed box arms the audited bypass and records this reason.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            VStack(alignment: .leading, spacing: 6) {
                Text("Orchestrator chat model (ollama)").font(.headline)
                if ollamaModels.isEmpty {
                    TextField("model id, e.g. qwen3:4b-instruct", text: $askModel)
                        .textFieldStyle(.roundedBorder)
                        .font(.body.monospaced())
                } else {
                    Picker("Model", selection: $askModel) {
                        Text(verbatim: "(provider default)").tag("")
                        ForEach(ollamaModels, id: \.self) { name in
                            Text(verbatim: name).tag(name)
                        }
                    }
                    .labelsHidden()
                }
                HStack(spacing: 8) {
                    Button("Refresh models") { loadOllamaModels() }
                    Text(verbatim: "\(ollamaModels.count) installed").font(.caption).foregroundStyle(.secondary)
                }
                if let ollamaNote {
                    Text(verbatim: ollamaNote).font(.caption).foregroundStyle(.orange)
                }
                Text("Answers the Chat tab. Empty uses the provider default; the first non-embedding model answers when the default is not installed.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            VStack(alignment: .leading, spacing: 6) {
                Text("Workers inventory").font(.headline)
                Text(verbatim: workersInventory).font(.caption.monospaced()).foregroundStyle(.secondary).lineLimit(1).truncationMode(.middle)
                Text("Cursor, Codex, Claude Code, Muse, OpenCode, and OMP. Created automatically. Sync now uses it for occupancy.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            VStack(alignment: .leading, spacing: 6) {
                Text("Remote VCTO (Tailscale, read-only)").font(.headline)
                TextField("http://runner.tailnet:8089", text: $remoteVCTOBaseURL)
                    .textFieldStyle(.roundedBorder)
                    .font(.body.monospaced())
                if !DashboardPreferences.isValidRemoteVCTOBaseURL(remoteVCTOBaseURL) {
                    Text("Must be http:// + Tailscale hostname (e.g. http://runner.tailnet:8089). Loopback is denied.")
                        .font(.caption).foregroundStyle(.red)
                } else {
                    Text("Polls /healthz + /v1/snapshot every 30s when set. Tailscale ACL is the perimeter; no in-app auth. Local remains primary.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            VStack(alignment: .leading, spacing: 4) {
                Text("Home store").font(.headline)
                Text(verbatim: VCTOPaths.dashboardSnapshotURL.path)
                    .font(.caption.monospaced()).foregroundStyle(.secondary)
                Text(verbatim: VCTOPaths.ledgerPath)
                    .font(.caption.monospaced()).foregroundStyle(.secondary)
                Text(verbatim: VCTOPaths.repositoriesURL.path)
                    .font(.caption.monospaced()).foregroundStyle(.secondary)
            }
            HStack {
                Spacer()
                Button("Cancel") { dismiss() }
                Button("Save") {
                    DashboardPreferences.monitoredRepositories = repos
                    DashboardPreferences.workersInventoryPath = workersInventory.trimmingCharacters(in: .whitespacesAndNewlines)
                    DashboardPreferences.linearProfile = linearProfile.trimmingCharacters(in: .whitespacesAndNewlines)
                    DashboardPreferences.defaultLinearTeam = linearTeam.trimmingCharacters(in: .whitespacesAndNewlines)
                    DashboardPreferences.defaultOwner = linearOwner.trimmingCharacters(in: .whitespacesAndNewlines)
                    DashboardPreferences.reviewChannel = reviewChannel.trimmingCharacters(in: .whitespacesAndNewlines)
                    DashboardPreferences.reviewReviewer = reviewReviewer.trimmingCharacters(in: .whitespacesAndNewlines)
                    DashboardPreferences.overrideReason = overrideReason.trimmingCharacters(in: .whitespacesAndNewlines)
                    DashboardPreferences.overrideConfirmed = overrideConfirmed
                    DashboardPreferences.askModel = askModel.trimmingCharacters(in: .whitespacesAndNewlines)
                    let trimmedRemote = remoteVCTOBaseURL.trimmingCharacters(in: .whitespacesAndNewlines)
                    if trimmedRemote.isEmpty {
                        DashboardPreferences.remoteVCTOBaseURL = nil
                    } else if DashboardPreferences.isValidRemoteVCTOBaseURL(trimmedRemote) {
                        DashboardPreferences.remoteVCTOBaseURL = trimmedRemote
                    }
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
            }
        }
        .padding(24)
        .frame(width: 640)
        .task {
            WorkersInventory.ensureDefault()
            let loaded = await loadLinearDirectory()
            linearDirectory = loaded.directory
            linearDirectoryNote = loaded.note
            loadOllamaModels()
        }
    }

    private func addRepository() {
    let name = newRepoName.trimmingCharacters(in: .whitespacesAndNewlines)
    let path = newRepoPath.trimmingCharacters(in: .whitespacesAndNewlines)
    guard MonitoredRepositoryStore.isValidName(name) else {
        repoNote = "Repository name is owner/repo."
        return
    }
    var isDirectory: ObjCBool = false
    guard !path.isEmpty, FileManager.default.fileExists(atPath: path, isDirectory: &isDirectory), isDirectory.boolValue else {
        repoNote = "Choose the local checkout for \(name)."
        return
    }
    guard !repos.contains(where: { $0.name.caseInsensitiveCompare(name) == .orderedSame }) else {
        repoNote = "\(name) is already monitored."
        return
    }
    repos.append(MonitoredRepository(name: name, path: path))
    newRepoName = ""
    newRepoPath = ""
        repoNote = nil
    }

    private func browseCheckout() {
    let panel = NSOpenPanel()
    panel.canChooseFiles = false
    panel.canChooseDirectories = true
    panel.allowsMultipleSelection = false
    panel.prompt = "Choose"
    guard panel.runModal() == .OK, let url = panel.url else { return }
    newRepoPath = url.path
    if newRepoName.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty, let name = GitHubCheckout.ownerRepo(at: url.path) {
            newRepoName = name
        }
    }

    private func loadOllamaModels() {
        ollamaNote = nil
        Task {
            guard let data = try? await URLSession.shared.data(from: URL(string: "http://127.0.0.1:11434/api/tags")!).0,
                  let decoded = try? JSONDecoder().decode(OllamaTags.self, from: data) else {
                ollamaNote = "Ollama is not answering on 127.0.0.1:11434."
                return
            }
            ollamaModels = decoded.models.map(\.name)
            if !askModel.isEmpty, !ollamaModels.contains(askModel) {
                ollamaNote = "Saved model \(askModel) is no longer installed."
            }
        }
    }
}

private struct OllamaTags: Decodable {
    struct Entry: Decodable { let name: String }
    let models: [Entry]
}

enum GitHubCheckout {
    static func ownerRepo(at path: String) -> String? {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/git")
        process.arguments = ["-C", path, "remote", "get-url", "origin"]
        let pipe = Pipe()
        process.standardOutput = pipe
        process.standardError = Pipe()
        do {
            try process.run()
        } catch {
            return nil
        }
        process.waitUntilExit()
        guard process.terminationStatus == 0 else { return nil }
        let text = String(data: pipe.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) ?? ""
        return GitHubRemoteURL.ownerRepo(from: text)
    }
}

struct LinearPartyPicker: View {
    let title: String
    let parties: [LinearDirectory.Party]
    @Binding var selection: String

    var body: some View {
        Picker(title, selection: $selection) {
            if selection.isEmpty {
                Text("Choose").tag("")
            }
            ForEach(rows) { party in
                Text(party.label).tag(party.id)
            }
        }
        .frame(maxWidth: 280)
    }

    private var rows: [LinearDirectory.Party] {
        if selection.isEmpty || parties.contains(where: { $0.id == selection }) {
            return parties
        }
        return [LinearDirectory.Party(id: selection, name: selection)] + parties
    }
}

struct LinearIssueChoice: Decodable, Identifiable, Hashable {
    let identifier: String
    let title: String
    let state: String
    var id: String { identifier }

    var label: String { "\(identifier)  \(title)" }
}

struct LinearIssuePicker: View {
    let issues: [LinearIssueChoice]
    @Binding var selection: String
    var initialState: String = "all"
    @State private var open = false
    @State private var query = ""
    @State private var stateFilter = "all"

    var body: some View {
        Button {
            open.toggle()
        } label: {
            HStack(spacing: 6) {
                Text(selectedLabel).lineLimit(1)
                Spacer(minLength: 4)
                Image(systemName: "chevron.up.chevron.down").font(.caption2)
            }
            .frame(minWidth: 220, maxWidth: 360)
        }
        .buttonStyle(.bordered)
        .popover(isPresented: $open, arrowEdge: .bottom) {
            VStack(alignment: .leading, spacing: 8) {
                Picker("State", selection: $stateFilter) {
                    Text("All open").tag("all")
                    Text("Triage").tag("triage")
                    Text("Todo").tag("todo")
                    Text("In progress").tag("in_progress")
                    Text("In review").tag("in_review")
                    Text("Backlog").tag("backlog")
                    Text("Other").tag("other")
                }
                .pickerStyle(.menu)
                TextField("Filter by title", text: $query)
                    .textFieldStyle(.roundedBorder)
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 2) {
                        if shown.isEmpty {
                            Text(emptyNote).font(.caption).foregroundStyle(.secondary)
                        }
                        ForEach(shown) { issue in
                            Button {
                                selection = issue.identifier
                                open = false
                            } label: {
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(verbatim: "\(issue.identifier) · \(issueStateName(issue.state))")
                                        .font(.caption.monospaced())
                                    Text(verbatim: issue.title).lineLimit(2)
                                }
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(.vertical, 4)
                                .padding(.horizontal, 6)
                                .background(issue.identifier == selection ? Color.accentColor.opacity(0.15) : Color.clear, in: RoundedRectangle(cornerRadius: 4))
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
                if matched.count > shown.count {
                    Text("Showing the newest \(shown.count) of \(matched.count). Filter to narrow.")
                        .font(.caption2).foregroundStyle(.secondary)
                }
            }
            .padding(10)
            .frame(width: 420, height: 360)
        }
        .onAppear {
            if stateFilter == "all" && initialState != "all" {
                stateFilter = initialState
            }
        }
    }

    private var selectedLabel: String {
        if let issue = issues.first(where: { $0.identifier == selection }) {
            return issue.label
        }
        if selection.isEmpty { return issues.isEmpty ? "No issues loaded" : "Choose issue" }
        return selection
    }

    private var matched: [LinearIssueChoice] {
        issues.filter { stateFilter == "all" || $0.state == stateFilter }.filter { issue in
            let needle = query.trimmingCharacters(in: .whitespacesAndNewlines)
            if needle.isEmpty { return true }
            return issue.title.localizedCaseInsensitiveContains(needle) || issue.identifier.localizedCaseInsensitiveContains(needle)
        }
    }

    private var shown: [LinearIssueChoice] { Array(matched.prefix(150)) }

    private var emptyNote: String {
        if issues.isEmpty { return "Sync to load issue titles." }
        if stateFilter == "triage" { return "No issues in Triage." }
        return "No issues match."
    }
}

func issueStateName(_ state: String) -> String {
    switch state {
    case "in_progress": return "In progress"
    case "in_review": return "In review"
    case "todo": return "Todo"
    case "triage": return "Triage"
    case "backlog": return "Backlog"
    default: return state.replacingOccurrences(of: "_", with: " ").capitalized
    }
}

func loadLinearDirectory() async -> (directory: LinearDirectory?, note: String?) {
    guard let path = temperPath() else {
        return (nil, "The temper CLI was not found.")
    }
    let result = await TemperCLI(path: path, profile: DashboardPreferences.linearProfile).run(["vcto", "linear", "directory"])
    guard result.ok, let data = result.stdout, let directory = try? JSONDecoder().decode(LinearDirectory.self, from: data) else {
        let stderr = result.stderr.trimmingCharacters(in: .whitespacesAndNewlines)
        return (nil, stderr.isEmpty ? "Linear teams and members did not load." : stderr)
    }
    if directory.members.isEmpty {
        return (directory, "Linear returned no members.")
    }
    return (directory, nil)
}