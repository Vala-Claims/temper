import AppKit
import SwiftUI
import TemperCore
import UniformTypeIdentifiers

/// One section per view; the sidebar list switches between them.
enum DashboardTab: String, CaseIterable, Identifiable {
    case overview = "Overview"
    case cycle = "Board"
    case timeline = "Timeline"
    case control = "Control"
    case work = "Work"
    case acceptance = "Evidence"
    case triage = "Triage"
    case assign = "Assign"
    case chat = "Chat"
    var id: String { rawValue }
    var icon: String {
        switch self {
        case .overview: "square.grid.2x2"
        case .cycle: "list.bullet.rectangle"
        case .timeline: "chart.xyaxis.line"
        case .control: "slider.horizontal.3"
        case .work: "hammer"
        case .acceptance: "checkmark.seal"
        case .triage: "number"
        case .assign: "person.2"
        case .chat: "bubble.left.and.bubble.right"
        }
    }
}

struct FactoryDashboard: View {
    // The shell owns state so changing sidebar tabs preserves drafts and previews.
    @State var snapshot: Snapshot?
    @State var source = ""
    @State var vctoTarget: VCTOTarget?
    @State var targetBusy = false
    @State var repo: String?
    @State private var opening = false
    @State var failure: String?
    @State private var showingConnectors = false
    @State var watchedURL: URL?
    @State var historySeries: HistorySeries?
    @State var historyWindow = "48h"
    @State private var historyCycle = "All"
    @State var historyNote: String?
    @State var historyBusy = false
    @State var activePauses: [FactoryPause]?
    @State var pauseNote: String?
    @State var pauseBusy = false
    @State var workClaims: [DispatchClaim]?
    @State var workRuns: [RunSummary]?
    @State var workExternal: [Snapshot.ExternalSession]?
    @State var workNote: String?
    @State var workBusy = false
    @State var dispatchPreview: DispatchDecision?
    @State var dispatchBusy = false
    @State var dispatchNote: String?
    @State var dispatchJob = ""
    @State var dispatchWorker = ""
    @State var dispatchModel = ""
    @State var dispatchGoal = ""
    @State var scheduleReport: ScheduleReport?
    @State var scheduleBusy = false
    @State var scheduleNote: String?
    @State var conductorReport: ConductorReport?
    @State var conductorBusy = false
    @State var conductorNote: String?
    @State var acceptanceBundlePath = ""
    @State var acceptanceReport: AcceptanceReport?
    @State var acceptanceBusy = false
    @State var acceptanceNote: String?
    @State var closureReport: ClosureReport?
    @State var closureBusy = false
    @State var closureNote: String?
    @State var resolveRunID = ""
    @State var resolveNotes: [String: String] = [:]
    @State var reviewBusy = false
    @State var reviewNotes: [String: String] = [:]
    @State var assignIssue = ""
    @State var assignTeam = ""
    @State var assignOwner = ""
    @State var linearDirectory: LinearDirectory?
    @State var linearDirectoryNote: String?
    @State var issueChoices: [LinearIssueChoice] = []
    @State var issueChoicesNote: String?
    @State var assignWorker = ""
    @State var assignModel = ""
    @State var assignCheckout = ""
    @State var assignCursorAddOnOK = false
    @State var assignResult: AssignOutcome?
    @State var assignBusy = false
    @State var assignNote: String?
    @State var assignLog: String?
    @State var triageResult: TriageOutcome?
    @State var triageBusy = false
    @State var triageNote: String?
    @State var triageDecider = false
    @State var publishTitle = ""
    @State var publishBase = "main"
    @State var publishDraft = false
    @State var publishBusy = false
    @State var publishNote: String?
    @State var publishResult: PublishOutcome?
    @State var publishRunID = ""
    @State var handoffPR = ""
    @State var handoffHead = ""
    @State var handoffPreview: HandoffOutcome?
    @State var handoffNote: String?
    @State var askQuestion = ""
    @State var askProvider = "ollama"
    @State var askModel = DashboardPreferences.askModel
    @State var askTranscript: [DashboardChat.AskTurn] = []
    @State var askNote: String?
    @State var askBusy = false
    @State var watchedBookmark: Data?
    @State var lastModified: Date?
    @State var lastRefreshed: Date = .now
    @State var refreshWarning: String?
    @Environment(\.openSettings) private var openSettings
    @State var syncBusy = false
    @State var syncNote: String?
    @Environment(DashboardModel.self) var model
    @State var selectedIssue: Snapshot.Issue?

    // Remote (Tailscale read-only) — local remains primary.
    @State var remoteSnapshot: Snapshot?
    @State var remoteHealthOK: Bool?
    @State var remoteError: String?
    @State var remoteETag: String?
    @State var remoteHost: String?
    @State var remoteObservedAt: Date?

    private let refreshInterval: TimeInterval = 5
    private let remotePollInterval: TimeInterval = 30
    private static let defaultAssignRepo = "Vala-Claims/temper"

    var body: some View {
        Group {
            if let snapshot {
                dashboard(snapshot)
            } else {
                VStack(spacing: 12) {
                    ContentUnavailableView("No snapshot loaded", systemImage: "tray",
                                           description: Text("Run a sync in-app, or open an existing snapshot file (⌘O)."))
                    if let target = vctoTarget {
                        Text(verbatim: "Active repository: \(target.activeRepo)\(activeSourceSuffix(target.source))")
                            .font(.callout).foregroundStyle(.secondary)
                    }
                    Button(syncBusy ? "Syncing…" : "Sync now", systemImage: "arrow.triangle.2.circlepath") { syncNow() }
                        .disabled(syncBusy)
                    if let note = syncNote {
                        Text(verbatim: note).font(.caption).foregroundStyle(.orange)
                    }
                }
            }
        }
        .frame(minWidth: 675, minHeight: 500)
        .toolbar {
            Button("Settings…", systemImage: "gearshape") { openSettings() }
                .help("Linear profile, checkout path, and VCTO home store paths (⌘,)")
            Button("Connectors…", systemImage: "puzzlepiece.extension") { showingConnectors = true }
                .keyboardShortcut("k")
                .help("Slack and other connector status (⌘K)")
            Button("Open Snapshot…", systemImage: "folder") { opening = true }
                .keyboardShortcut("o")
                .help("Open a temper vcto sync JSON snapshot (⌘O)")
            Button("Sync now", systemImage: "arrow.triangle.2.circlepath") { syncNow() }
                .keyboardShortcut("s")
                .disabled(syncBusy)
                .help("Run temper vcto sync in-app and reload the snapshot (⌘S)")
            Button("Refresh", systemImage: "arrow.clockwise") { refreshIfChanged(force: true) }
                .keyboardShortcut("r")
                .disabled(watchedURL == nil)
                .help("Reload the watched snapshot from disk (⌘R)")
            Button("Load Sample", systemImage: "doc.text.magnifyingglass") { loadSample() }
                .help("Replace the view with bundled demo snapshot data")
        }
        .fileImporter(isPresented: $opening, allowedContentTypes: [.json]) { result in
            do {
                let url = try result.get()
                let access = url.startAccessingSecurityScopedResource()
                defer { if access { url.stopAccessingSecurityScopedResource() } }
                try load(url, label: url.lastPathComponent, watch: true)
            } catch {
                failure = "Could not read a version 1 Temper snapshot. The current view was not changed."
            }
        }
        .alert("Snapshot unavailable", isPresented: Binding(get: { failure != nil }, set: { if !$0 { failure = nil } })) {
            Button("OK", role: .cancel) { failure = nil }
        } message: { Text(failure ?? "") }
        .sheet(isPresented: $showingConnectors) {
            ConnectorsView()
        }
        .onChange(of: repo) { _, newValue in
            DashboardPreferences.persistRepoFilter(newValue)
        }
        .task {
            WorkersInventory.ensureDefault()
            refreshTarget()
            if snapshot == nil { loadDefaultSnapshot() }
        }
        .task(id: remotePollKey) {
            await pollRemoteLoop()
        }
    }

    // MARK: - View

    private func dashboard(_ data: Snapshot) -> some View {
        NavigationSplitView {
            VStack(alignment: .leading, spacing: 0) {
                List(DashboardTab.allCases, selection: Bindable(model).tab) { choice in
                    Label(choice.rawValue, systemImage: choice.icon).tag(choice)
                }
                Divider()
                TimelineView(.periodic(from: .now, by: refreshInterval)) { time in
                    liveState(data, at: time.date)
                        .font(.caption)
                        .padding(8)
                }
            }
            .navigationSplitViewColumnWidth(min: 150, ideal: 170)
        } detail: {
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    dashboardHeader(data)
                    remoteBanner
                    if syncBusy {
                        HStack(spacing: 8) {
                            ProgressView().controlSize(.small)
                            Text("Syncing GitHub and Linear…").font(.callout).foregroundStyle(.secondary)
                        }
                    }
                    if let note = syncNote {
                        Label(note, systemImage: "exclamationmark.triangle")
                            .font(.callout)
                            .padding(10)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(.orange.opacity(0.12), in: RoundedRectangle(cornerRadius: 8))
                            .foregroundStyle(.secondary)
                    }
                    if let warning = refreshWarning {
                        Label(warning, systemImage: "exclamationmark.triangle")
                            .padding(10)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(.yellow.opacity(0.15), in: RoundedRectangle(cornerRadius: 8))
                            .foregroundStyle(.secondary)
                    }
                    tabContent(data)
                }
                .padding(24)
            }
        }
    }

    /// The selected section, scoped to the repository filter when one is set.
    @ViewBuilder
    private func tabContent(_ data: Snapshot) -> some View {
        switch model.tab {
        case .overview:
            DashboardOverview(data: data, repo: $repo)
        case .cycle:
            if let issue = selectedIssue {
                ticketDetail(issue, snapshot: data)
            } else {
                boardSection(data)
                schedulePassSection()
            }
        case .timeline:
            DashboardTimeline(historySeries: historySeries, historyWindow: $historyWindow,
                              historyCycle: $historyCycle, historyNote: historyNote,
                              historyBusy: historyBusy, historyReload: historyReload)
        case .control:
            factorySection()
        case .work:
            workSection(snapshot)
        case .acceptance:
            acceptanceSection()
        case .triage:
            triageSection()
        case .assign:
            assignSection()
        case .chat:
            DashboardChat(askTranscript: askTranscript, askBusy: askBusy, askNote: askNote,
                          askQuestion: $askQuestion, askRun: askRun)
        }
    }

    private func dashboardHeader(_ data: Snapshot) -> some View {
        HStack(alignment: .top) {
            VStack(alignment: .leading, spacing: 5) {
                Text("Software factory").font(.largeTitle.bold()).accessibilityAddTraits(.isHeader)
                Text(verbatim: source + (data.cached == true ? " · Cached snapshot" : " · Read-only snapshot"))
                    .foregroundStyle(.secondary)
                if let activeRepo = data.activeRepo {
                    Text("Active repository: \(activeRepo)\(activeSourceSuffix(data.activeSource))")
                        .font(.callout).foregroundStyle(.secondary)
                } else if let target = vctoTarget {
                    Text("Active repository: \(target.activeRepo)\(activeSourceSuffix(target.source))")
                        .font(.callout).foregroundStyle(.secondary)
                }
                if repo != nil, let selected = repo {
                    Text(verbatim: "Viewing: \(selected)")
                        .font(.callout.bold())
                }
            }
            Spacer()
            Picker("Repository", selection: $repo) {
                Text("All repositories").tag(nil as String?)
                ForEach(data.repositories, id: \.self) { name in Text(verbatim: name).tag(Optional(name)) }
            }
            .fixedSize()
        }
    }

    /// liveState renders the freshness line and triggers the file-watch poll
    /// on each TimelineView tick. Running the refresh here keeps the cadence
    /// aligned with the UI clock without a separate Task actor.
    private func liveState(_ snapshot: Snapshot, at now: Date) -> some View {
        if watchedURL != nil {
            Task { @MainActor in refreshIfChanged(force: false) }
        }
        let fresh = snapshot.sources.freshness(at: now)
        let status = fresh == .fresh ? "Recent observations" : fresh == .stale ? "Stale observations" : "Observation time unavailable"
        let suffix: String
        if watchedURL != nil {
            suffix = " · Auto-refresh every \(Int(refreshInterval))s · Last loaded \(lastRefreshed.formatted(date: .omitted, time: .standard))"
        } else {
            suffix = " · Static snapshot"
        }
        return VStack(alignment: .leading, spacing: 5) {
            Label(status, systemImage: fresh == .fresh ? "clock" : "exclamationmark.triangle")
                .font(.headline)
            Text("GitHub: \(snapshot.sources.githubObservedAt.formatted()) · Linear: \(snapshot.sources.linearObservedAt.formatted())\(suffix)")
                .font(.callout).foregroundStyle(.secondary)
        }
    }

    /// card is the shared panel for list rows: one rounded quaternary tile.
    func card<Content: View>(@ViewBuilder _ content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: 4, content: content)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(10)
            .background(.quaternary, in: RoundedRectangle(cornerRadius: 8))
    }

    /// issueCards lists the synced Linear issues inline so the current
    /// state is visible without opening the picker; tapping selects.
    func issueCards(_ choices: [LinearIssueChoice], state: String? = nil) -> some View {
        let shown = Array(choices.filter { state == nil || $0.state == state }.prefix(30))
        return VStack(alignment: .leading, spacing: 6) {
            if shown.isEmpty {
                empty(choices.isEmpty ? "Sync to load issue titles." : "No issues in this state.")
            }
            ForEach(shown) { issue in
                Button {
                    assignIssue = issue.identifier
                } label: {
                    card {
                        HStack(spacing: 6) {
                            Text(verbatim: issue.identifier).font(.caption.monospaced().bold())
                            Text(verbatim: issueStateName(issue.state)).font(.caption2).foregroundStyle(.secondary)
                            if issue.identifier == assignIssue {
                                Image(systemName: "checkmark.circle.fill").font(.caption2).foregroundStyle(Color.accentColor)
                            }
                        }
                        Text(verbatim: issue.title).font(.caption).lineLimit(2)
                    }
                }
                .buttonStyle(.plain)
            }
            if choices.count > shown.count {
                Text(verbatim: "Showing \(shown.count) of \(choices.count). Filter in the picker to narrow.")
                    .font(.caption2).foregroundStyle(.secondary)
            }
        }
    }

    var effectiveRepo: String {
        if let repo { return repo }
        if let active = snapshot?.activeRepo { return active }
        return Self.defaultAssignRepo
    }

    var assignRepo: String { effectiveRepo }

    /// activeSourceSuffix labels how the active repository was chosen. The
    /// `active_source` field is written by `temper vcto sync` and reflects
    /// the same precedence (`flag > config > git > default`) that drives
    /// `temper vcto target`.
    private func activeSourceSuffix(_ source: String?) -> String {
        switch source {
        case "flag": return " · from --repo flag"
        case "config": return " · from vcto.default_repo"
        case "git": return " · from current git checkout"
        case "default": return " · shipped default"
        default: return ""
        }
    }

    // MARK: - Remote banner

    private var remotePollKey: String {
        DashboardPreferences.remoteVCTOBaseURL ?? ""
    }

    @ViewBuilder
    private var remoteBanner: some View {
        if let base = DashboardPreferences.remoteVCTOBaseURL, !base.isEmpty {
            Group {
                if let snap = remoteSnapshot {
                    let host = remoteHost ?? URL(string: base)?.host ?? "remote"
                    let time = remoteObservedAt?.formatted(date: .omitted, time: .standard) ?? snap.generatedAt.formatted(date: .omitted, time: .standard)
                    let reviewSegment: String = {
                        if let c = conductorReport, let banner = c.reviewBanner { return " • \(banner)" }
                        return ""
                    }()
                    Label("Remote: \(host) @ \(time) • open \(snap.fleetOpenPRCount) • in_review \(snap.fleetInReviewCount)\(reviewSegment)",
                          systemImage: remoteHealthOK == true ? "antenna.radiowaves.left.and.right" : "antenna.radiowaves.left.and.right.slash")
                        .font(.caption)
                        .padding(8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(.blue.opacity(0.08), in: RoundedRectangle(cornerRadius: 8))
                } else if let err = remoteError {
                    Label("Remote: \(err)", systemImage: "exclamationmark.triangle")
                        .font(.caption).foregroundStyle(.secondary)
                        .padding(8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(.orange.opacity(0.1), in: RoundedRectangle(cornerRadius: 8))
                } else {
                    Label("Remote: \(URL(string: base)?.host ?? base) — checking…", systemImage: "antenna.radiowaves.left.and.right")
                        .font(.caption).foregroundStyle(.secondary)
                        .padding(8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(.quaternary, in: RoundedRectangle(cornerRadius: 8))
                }
            }
        }
    }

    private func pollRemoteLoop() async {
        guard let baseStr = DashboardPreferences.remoteVCTOBaseURL,
              let baseURL = RemoteVCTOConfig.validatedURL(baseStr) else { return }
        await pollRemoteOnce(baseURL: baseURL)
        while !Task.isCancelled {
            try? await Task.sleep(for: .seconds(remotePollInterval))
            guard let latest = DashboardPreferences.remoteVCTOBaseURL,
                  let u = RemoteVCTOConfig.validatedURL(latest), u == baseURL else { break }
            await pollRemoteOnce(baseURL: baseURL)
        }
    }

    private func pollRemoteOnce(baseURL: URL) async {
        let store = RemoteSnapshotStore(baseURL: baseURL)
        // Healthz best-effort
        let health = await store.fetchHealthz()
        if case .success(let h) = health { remoteHealthOK = h.ok } else { remoteHealthOK = nil }
        remoteHost = baseURL.host
        let snapResult = await store.fetchSnapshot(etag: remoteETag)
        switch snapResult {
        case .notModified: break
        case .success(let data, let etag):
            if let decoded = try? Snapshot.decode(data) {
                remoteSnapshot = decoded
                remoteObservedAt = decoded.generatedAt
                remoteETag = etag
                remoteError = nil
            } else {
                remoteError = "Remote snapshot decode failed"
            }
        case .failure(let status, let body):
            if status == -1 {
                remoteError = body.isEmpty ? "Remote unreachable" : body
            } else {
                remoteError = "Remote \(status)"
            }
        }
    }
}

@MainActor
func section<Content: View>(_ title: String, @ViewBuilder content: () -> Content) -> some View {
    VStack(alignment: .leading, spacing: 10) {
        Text(title).font(.title3.bold()).accessibilityAddTraits(.isHeader)
        Divider()
        content()
    }
    .frame(maxWidth: .infinity, alignment: .leading)
}

@MainActor
func empty(_ message: String) -> some View { Text(message).foregroundStyle(.secondary) }
