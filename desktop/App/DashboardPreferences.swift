import Foundation
import TemperCore

/// UserDefaults-backed dashboard preferences (checkout path, repo filter, sync profile).
enum DashboardPreferences {
    private static let checkoutPathKey = "temper.dashboard.checkoutPath"
    private static let repoFilterKey = "temper.dashboard.repoFilter"
    private static let legacyRepoKey = "temper.dashboard.lastSelectedRepo"
    private static let linearProfileKey = "temper.dashboard.linearProfile"
    private static let linearTeamKey = "temper.dashboard.linearTeam"
    private static let linearOwnerKey = "temper.dashboard.linearOwner"
    private static let workersInventoryKey = "temper.dashboard.workersInventory"
    private static let reviewChannelKey = "temper.dashboard.reviewChannel"
    private static let reviewReviewerKey = "temper.dashboard.reviewReviewer"
    private static let overrideReasonKey = "temper.dashboard.overrideReason"
    private static let overrideConfirmedKey = "temper.dashboard.overrideConfirmed"
    private static let askModelKey = "temper.dashboard.askModel"

    /// Stored when the operator explicitly chooses All repositories.
    static let allRepositoriesToken = RepoFilterResolver.allRepositoriesToken

    static var checkoutPath: String {
        get { UserDefaults.standard.string(forKey: checkoutPathKey) ?? "" }
        set { UserDefaults.standard.set(newValue, forKey: checkoutPathKey) }
    }

    /// Repositories Sync now watches. Stored at `~/.config/temper/vcto/repositories.json`.
    /// A missing file is filled once from the legacy checkout path when `origin` is GitHub.
    static var monitoredRepositories: [MonitoredRepository] {
        get {
            let url = VCTOPaths.repositoriesURL
            if FileManager.default.fileExists(atPath: url.path) {
                return MonitoredRepositoryStore.load(from: url)
            }
            return migratedFromCheckout()
        }
        set {
            VCTOPaths.ensureDirectory()
            try? MonitoredRepositoryStore.save(newValue, to: VCTOPaths.repositoriesURL)
            if let path = newValue.first(where: { !$0.path.isEmpty })?.path {
                checkoutPath = path
            }
        }
    }

    /// Checkout for the selected repository, else the first stored path, else the legacy single path.
    static func checkoutPath(matching repoName: String?) -> String {
        let rows = monitoredRepositories
        if let repoName, let match = rows.first(where: { $0.name.caseInsensitiveCompare(repoName) == .orderedSame }), !match.path.isEmpty {
            return match.path
        }
        if let first = rows.first(where: { !$0.path.isEmpty })?.path {
            return first
        }
        return checkoutPath.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private static func migratedFromCheckout() -> [MonitoredRepository] {
        let checkout = checkoutPath.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !checkout.isEmpty, let name = GitHubCheckout.ownerRepo(at: checkout) else { return [] }
        let rows = [MonitoredRepository(name: name, path: checkout)]
        VCTOPaths.ensureDirectory()
        try? MonitoredRepositoryStore.save(rows, to: VCTOPaths.repositoriesURL)
        return rows
    }

    /// Dispatch-style worker inventory JSON for sync occupancy (`--workers`).
    static var workersInventoryPath: String {
        get {
            let stored = UserDefaults.standard.string(forKey: workersInventoryKey) ?? ""
            return stored.isEmpty ? VCTOPaths.workersInventoryURL.path : stored
        }
        set { UserDefaults.standard.set(newValue, forKey: workersInventoryKey) }
    }

    static var linearProfile: String {
        get {
            let value = UserDefaults.standard.string(forKey: linearProfileKey) ?? ""
            return value.isEmpty ? "work" : value
        }
        set { UserDefaults.standard.set(newValue, forKey: linearProfileKey) }
    }

    static var defaultLinearTeam: String {
        get { UserDefaults.standard.string(forKey: linearTeamKey) ?? "" }
        set { UserDefaults.standard.set(newValue, forKey: linearTeamKey) }
    }

    static var defaultOwner: String {
        get { UserDefaults.standard.string(forKey: linearOwnerKey) ?? "" }
        set { UserDefaults.standard.set(newValue, forKey: linearOwnerKey) }
    }

    /// Slack channel for `vcto review remind --channel`.
    static var reviewChannel: String {
        get { UserDefaults.standard.string(forKey: reviewChannelKey) ?? "" }
        set { UserDefaults.standard.set(newValue, forKey: reviewChannelKey) }
    }

    /// Slack user id for `vcto review remind --reviewer`.
    static var reviewReviewer: String {
        get { UserDefaults.standard.string(forKey: reviewReviewerKey) ?? "" }
        set { UserDefaults.standard.set(newValue, forKey: reviewReviewerKey) }
    }

    /// Reason recorded by `vcto review override --reason`.
    static var overrideReason: String {
        get { UserDefaults.standard.string(forKey: overrideReasonKey) ?? "" }
        set { UserDefaults.standard.set(newValue, forKey: overrideReasonKey) }
    }

    /// When set, Override passes `--confirm` and runs the audited bypass.
    /// Off, Override only previews the refusal.
    static var overrideConfirmed: Bool {
        get { UserDefaults.standard.bool(forKey: overrideConfirmedKey) }
        set { UserDefaults.standard.set(newValue, forKey: overrideConfirmedKey) }
    }

    /// Ollama model id for the orchestrator chat; empty = provider default.
    static var askModel: String {
        get { UserDefaults.standard.string(forKey: askModelKey) ?? "" }
        set { UserDefaults.standard.set(newValue, forKey: askModelKey) }
    }

    /// Optional Tailscale-only remote VCTO base URL. Validated http + Tailscale hostname.
    static var remoteVCTOBaseURL: String? {
        get { VCTOPaths.remoteVCTOBaseURLString }
        set { VCTOPaths.remoteVCTOBaseURLString = newValue }
    }

    static func isValidRemoteVCTOBaseURL(_ raw: String) -> Bool {
        if raw.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return true } // empty = clear
        return RemoteVCTOConfig.normalizedValidated(raw) != nil
    }

    /// `nil` = never set (use smart defaults). `*` = All repositories. Else a repo name.
    static var repoFilterToken: String? {
        get {
            if UserDefaults.standard.object(forKey: repoFilterKey) != nil {
                return UserDefaults.standard.string(forKey: repoFilterKey)
            }
            if let legacy = UserDefaults.standard.string(forKey: legacyRepoKey) {
                return legacy
            }
            return nil
        }
        set {
            UserDefaults.standard.removeObject(forKey: legacyRepoKey)
            if let newValue {
                UserDefaults.standard.set(newValue, forKey: repoFilterKey)
            } else {
                UserDefaults.standard.removeObject(forKey: repoFilterKey)
            }
        }
    }

    static func persistRepoFilter(_ repo: String?) {
        if let repo {
            repoFilterToken = repo
        } else {
            repoFilterToken = allRepositoriesToken
        }
    }

    /// Resolves the picker selection after a snapshot load or refresh.
    static func resolvedRepoFilter(for snapshot: Snapshot, current: String?) -> String? {
        RepoFilterResolver.resolve(
            repositoryNames: snapshot.repositories,
            enrolledRepos: snapshot.enrolledRepos,
            activeRepo: snapshot.activeRepo,
            savedFilter: repoFilterToken,
            currentSelection: current)
    }
}

/// WorkersInventory is the dispatch file the assign menu reads. The dashboard
/// creates `~/.config/temper/vcto/workers.json` when it is missing.
enum WorkersInventory {
    private static let adapters: [(id: String, agent: String, provider: String, quota: String)] = [
        ("cursor", "cursor", "cursor", "cursor"),
        ("codex", "codex", "openai", "openai-codex"),
        ("claude", "claude-code", "anthropic", "anthropic"),
        ("muse", "muse", "meta", "muse"),
        ("opencode", "opencode", "opencode", "opencode"),
        ("omp", "omp", "omp", "omp"),
    ]

    static func ensureDefault() {
        let url = URL(fileURLWithPath: DashboardPreferences.workersInventoryPath)
        let repos = DashboardPreferences.monitoredRepositories.map(\.name)
        let enrolled = repos.isEmpty ? ["Vala-Claims/temper"] : repos
        if !FileManager.default.fileExists(atPath: url.path) {
            write(enrolled, requestRepo: enrolled[0], to: url)
            return
        }
        mergeMissing(enrolled, into: url)
    }

    /// Points the inventory's launch request at the repository being assigned
    /// and enrolls that repository on every worker.
    static func pinRequest(repo: String) {
        let url = URL(fileURLWithPath: DashboardPreferences.workersInventoryPath)
        ensureDefault()
        guard let data = try? Data(contentsOf: url),
              var root = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { return }
        var request = root["request"] as? [String: Any] ?? [:]
        request["repo"] = repo
        if request["role"] == nil { request["role"] = "build" }
        root["request"] = request
        if var workers = root["workers"] as? [[String: Any]] {
            for index in workers.indices {
                var enrolled = workers[index]["repos"] as? [String] ?? []
                if !enrolled.contains(where: { $0.caseInsensitiveCompare(repo) == .orderedSame }) {
                    enrolled.append(repo)
                }
                workers[index]["repos"] = enrolled
            }
            root["workers"] = workers
        }
        guard let encoded = try? JSONSerialization.data(withJSONObject: root, options: [.prettyPrinted, .sortedKeys]) else { return }
        try? encoded.write(to: url, options: .atomic)
    }

    private static func mergeMissing(_ repos: [String], into url: URL) {
        guard let data = try? Data(contentsOf: url),
              var root = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              var workers = root["workers"] as? [[String: Any]] else { return }
        let present = Set(workers.compactMap { $0["id"] as? String })
        let observed = ISO8601DateFormatter().string(from: Date())
        var added = false
        for adapter in adapters where !present.contains(adapter.id) {
            workers.append(workerFields(adapter, repos: repos, observed: observed))
            added = true
        }
        guard added else { return }
        root["workers"] = workers
        guard let encoded = try? JSONSerialization.data(withJSONObject: root, options: [.prettyPrinted, .sortedKeys]) else { return }
        try? encoded.write(to: url, options: .atomic)
    }

    private static func workerFields(_ adapter: (id: String, agent: String, provider: String, quota: String), repos: [String], observed: String) -> [String: Any] {
        [
            "id": adapter.id,
            "identity": adapter.id,
            "agent": adapter.agent,
            "provider": adapter.provider,
            "hermes_quota_key": adapter.quota,
            "repos": repos,
            "roles": ["build"],
            "health": "ready",
            "observed_at": observed,
            "valid_for_seconds": 86400,
            "capacity": 1,
            "active": 0,
            "quotas": [],
        ]
    }

    private static func write(_ repos: [String], requestRepo: String, to url: URL) {
        let observed = ISO8601DateFormatter().string(from: Date())
        let workers: [[String: Any]] = adapters.map { workerFields($0, repos: repos, observed: observed) }
        let root: [String: Any] = [
            "request": ["repo": requestRepo, "role": "build"],
            "workers": workers,
        ]
        guard let data = try? JSONSerialization.data(withJSONObject: root, options: [.prettyPrinted, .sortedKeys]) else { return }
        VCTOPaths.ensureDirectory()
        try? data.write(to: url, options: .atomic)
    }
}