import SwiftUI
import TemperCore

extension FactoryDashboard {
    // MARK: - Loading

    func load(_ url: URL, label: String, watch: Bool) throws {
        // Limit the amount read before decoding a user-selected file.
        let handle = try FileHandle(forReadingFrom: url)
        defer { try? handle.close() }
        let limit = 16 * 1024 * 1024
        let data = try handle.read(upToCount: limit + 1) ?? Data()
        guard data.count <= limit else { throw CocoaError(.fileReadTooLarge) }
        let decoded = try Snapshot.decode(data)
        snapshot = decoded
        source = label
        restoreRepoSelection(in: decoded)
        lastRefreshed = .now
        refreshWarning = nil
        if watch {
            watchedURL = url
            watchedBookmark = try? url.bookmarkData(options: .withSecurityScope)
            lastModified = (try? url.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate)
        } else {
            watchedURL = nil
            watchedBookmark = nil
            lastModified = nil
        }
    }

    func loadDefaultSnapshot() {
        VCTOPaths.ensureDirectory()
        let url = VCTOPaths.dashboardSnapshotURL
        if FileManager.default.fileExists(atPath: url.path) {
            do {
                try load(url, label: "Live snapshot", watch: true)
                return
            } catch {
                refreshWarning = "Could not read the home snapshot; loading sample data."
            }
        }
        loadSample()
    }

    func loadSample() {
        do {
            guard let url = Bundle.main.url(forResource: "sample-snapshot", withExtension: "json") else {
                throw CocoaError(.fileNoSuchFile)
            }
            try load(url, label: "Sample data", watch: false)
        } catch {
            failure = "The bundled sample snapshot could not be loaded."
        }
    }

    /// Keeps the repository filter across auto-refresh; single-repo enrollments open in detail by default.
    private func restoreRepoSelection(in data: Snapshot) {
        repo = DashboardPreferences.resolvedRepoFilter(for: data, current: repo)
    }

    /// Settings override snapshot `enrolled_teams` so a stale team UUID cannot zero out Linear counts.
    func resolvedEnrolledTeams(for snapshot: Snapshot) -> [String] {
        let configured = DashboardPreferences.defaultLinearTeam.trimmingCharacters(in: .whitespacesAndNewlines)
        if !configured.isEmpty {
            return [configured]
        }
        return snapshot.enrolledTeams ?? []
    }

    /// Runs a live `temper vcto sync` into the home snapshot, then reloads the file.
    func syncNow() {
        // Allow syncing even without a loaded snapshot so a fresh install can
        // run the scan in-app instead of importing a pre-built JSON file.
        let monitored = DashboardPreferences.monitoredRepositories.map(\.name)
        let repos: [String]
        let teams: [String]
        if let snapshot {
            repos = monitored.isEmpty ? (snapshot.enrolledRepos ?? snapshot.repositories) : monitored
            teams = resolvedEnrolledTeams(for: snapshot)
        } else {
            repos = monitored
            let team = DashboardPreferences.defaultLinearTeam.trimmingCharacters(in: .whitespacesAndNewlines)
            teams = team.isEmpty ? [] : [team]
        }
        guard !repos.isEmpty else {
            syncNote = "Add a repository in Settings."
            return
        }
        guard !teams.isEmpty else {
            syncNote = "No enrolled Linear team — set one in Settings."
            return
        }
        guard let path = temperPath() else {
            syncNote = "The temper CLI was not found; set TEMPER_BIN or install temper."
            return
        }
        VCTOPaths.ensureDirectory()
        syncBusy = true
        syncNote = nil
        var baseArgs = ["vcto", "sync"]
        for repoName in repos { baseArgs += ["--repo", repoName] }
        for team in teams { baseArgs += ["--linear-team", team] }
        let inventory = DashboardPreferences.workersInventoryPath.trimmingCharacters(in: .whitespacesAndNewlines)
        let checkout = DashboardPreferences.checkoutPath(matching: repo).trimmingCharacters(in: .whitespacesAndNewlines)
        if !inventory.isEmpty { baseArgs += ["--workers", inventory] }
        if !checkout.isEmpty { baseArgs += ["--checkout", checkout] }
        baseArgs += ["--operations"]
        let watchPath = VCTOPaths.prWatchURL.path
        if FileManager.default.fileExists(atPath: watchPath) {
            baseArgs += ["--watch-state", watchPath]
        }
        if !checkout.isEmpty {
            let runsPath = (checkout as NSString).appendingPathComponent(".temper/temper.db")
            if FileManager.default.fileExists(atPath: runsPath) {
                baseArgs += ["--runs-db", runsPath]
            }
        }
        let snapshotPath = VCTOPaths.dashboardSnapshotURL.path
        Task {
            defer { syncBusy = false }
            let result = await runLiveVCTOSync(
                temperPath: path,
                baseArgs: baseArgs,
                snapshotPath: snapshotPath,
                cwd: panelWorkingDirectory
            )
            if result.ok {
                watchedURL = VCTOPaths.dashboardSnapshotURL
                watchedBookmark = try? VCTOPaths.dashboardSnapshotURL.bookmarkData(options: .withSecurityScope)
                refreshIfChanged(force: true)
                historyReload()
                await reloadIssueChoices()
                syncNote = result.note
            } else {
                let stderr = trimStderr(result.stderr)
                syncNote = stderr.isEmpty ? "Sync did not complete." : stderr
            }
        }
    }

    /// Re-read the watched file when its modification date advances. Force bypasses the mtime guard.
    func refreshIfChanged(force: Bool = false) {
        guard let bookmark = watchedBookmark ?? watchedURL.flatMap({ try? $0.bookmarkData(options: .withSecurityScope) }) else {
            if let url = watchedURL {
                performRefresh(url: url, force: force)
            }
            return
        }
        var stale = false
        let url: URL
        do {
            url = try URL(resolvingBookmarkData: bookmark, options: .withSecurityScope, relativeTo: nil, bookmarkDataIsStale: &stale)
        } catch {
            refreshWarning = "Could not re-open the snapshot file for a live refresh."
            return
        }
        if stale {
            watchedBookmark = try? url.bookmarkData(options: .withSecurityScope)
        }
        let access = url.startAccessingSecurityScopedResource()
        defer { if access { url.stopAccessingSecurityScopedResource() } }
        performRefresh(url: url, force: force)
    }

    private func performRefresh(url: URL, force: Bool) {
        let modified = (try? url.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate)
        if !force, let modified, let lastModified, modified <= lastModified {
            return
        }
        do {
            try load(url, label: source.isEmpty ? url.lastPathComponent : source, watch: true)
        } catch {
            refreshWarning = "Last refresh at \(Date.now.formatted(date: .omitted, time: .standard)) could not be decoded. Showing the previous snapshot."
        }
    }

    /// runLiveVCTOSync prefers `vcto sync --output` on current CLIs; older builds
    /// without that flag fall back to capturing stdout and writing the snapshot file.
    private func runLiveVCTOSync(
        temperPath: String,
        baseArgs: [String],
        snapshotPath: String,
        cwd: String?
    ) async -> (ok: Bool, stderr: String, note: String?) {
        let withOutput = baseArgs + ["--output", snapshotPath]
        var result = await panelRun(path: temperPath, args: withOutput, cwd: cwd)
        if result.ok {
            return (true, "", nil)
        }
        if cliUnknownFlag(result.stderr, flag: "--output") {
            result = await panelRun(path: temperPath, args: baseArgs, cwd: cwd)
            guard result.ok, let data = result.stdout, !data.isEmpty else {
                return (false, result.stderr, nil)
            }
            do {
                let url = URL(fileURLWithPath: snapshotPath)
                try data.write(to: url, options: .atomic)
                return (true, "", "Snapshot written from CLI stdout (rebuild temper for native --output).")
            } catch {
                return (false, "Could not write \(snapshotPath): \(error)", nil)
            }
        }
        return (false, result.stderr, nil)
    }

    /// refreshTarget runs `temper vcto target` (read-only) and stores the
    /// active repository plus its source so the header can show it even before
    /// a snapshot is loaded.
    func refreshTarget() {
        guard let path = temperPath() else { return }
        targetBusy = true
        Task {
            defer { targetBusy = false }
            let result = await panelRun(path: path, args: ["vcto", "target"], cwd: panelWorkingDirectory)
            if result.ok, let data = result.stdout, let decoded = try? VCTOTarget.decode(data) {
                vctoTarget = decoded
            }
        }
    }

    func historyReload() {
        guard let snapshot else {
            historySeries = nil
            historyNote = nil
            return
        }
        let teams = resolvedEnrolledTeams(for: snapshot)
        let repos = snapshot.enrolledRepos ?? []
        guard !teams.isEmpty, !repos.isEmpty else {
            historySeries = nil
            historyNote = "History needs the enrolled teams in the snapshot: run temper vcto sync once with a current CLI."
            return
        }
        historyBusy = true
        historyNote = nil
        let window = historyWindow
        Task {
            defer { historyBusy = false }
            guard let path = temperPath() else {
                historyNote = "The temper CLI was not found; install it (go install github.com/Vala-Claims/temper/cmd/temper@latest) to read history."
                return
            }
            var args = ["vcto", "sync", "--history", "--window", window]
            for repo in repos { args += ["--repo", repo] }
            for team in teams { args += ["--linear-team", team] }
            let result = await panelRun(path: path, args: args)
            guard window == historyWindow else { return }
            if result.ok, let data = result.stdout, let decoded = try? HistorySeries.decode(data) {
                historySeries = decoded
                historyNote = nil
            } else {
                historyNote = (result.stderr.isEmpty ? "temper vcto sync --history did not answer." : result.stderr)
                historySeries = nil
            }
        }
    }
}
