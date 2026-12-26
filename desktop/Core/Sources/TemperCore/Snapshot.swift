import Foundation

public enum SnapshotError: Error, Equatable {
    case unsupportedVersion(Int)
    case invalidCounts
}

public enum Freshness: Equatable { case fresh, stale, unknown }

public struct Snapshot: Decodable, Sendable {
    public struct Sources: Decodable, Sendable {
        public let githubObservedAt: Date
        public let linearObservedAt: Date

        public func freshness(at now: Date, maximumAge: TimeInterval = 900) -> Freshness {
            guard githubObservedAt <= now, linearObservedAt <= now else { return .unknown }
            return now.timeIntervalSince(min(githubObservedAt, linearObservedAt)) <= maximumAge ? .fresh : .stale
        }
    }

    public struct PullRequest: Decodable, Identifiable, Sendable {
        public let repo: String
        public let number: Int
        public let title: String
        public let state: String
        public var id: String { "\(repo)#\(number)" }
        public var url: URL? {
            guard number > 0, repo.wholeMatch(of: /[A-Za-z0-9-]+\/[A-Za-z0-9_.-]+/) != nil,
                  !repo.hasSuffix("/.."), !repo.hasSuffix("/.") else { return nil }
            return URL(string: "https://github.com/\(repo)/pull/\(number)")
        }
    }

    public struct IssueAnchor: Decodable, Sendable, Equatable {
        public let id: String?
        public let name: String?

        public var label: String {
            if let name, !name.isEmpty { return name }
            return id ?? ""
        }
    }

    public struct Issue: Decodable, Identifiable, Sendable {
        public let id: String
        public let title: String
        public let stateChangedAt: Date
        public let blockers: [String]?
        public let priority: Int?
        public let priorityName: String?
        public let assignee: IssueAnchor?
        public let project: IssueAnchor?
        public let cycle: IssueAnchor?
        public let labels: [IssueAnchor]?
        public let tags: [IssueAnchor]?

        /// Caption under an issue title: priority, assignee, project, cycle, labels, and tags.
        public func metadataLine(identifier: String?) -> String {
            var parts: [String] = []
            if let identifier, !identifier.isEmpty { parts.append(identifier) }
            if let priorityName, !priorityName.isEmpty {
                parts.append(priorityName)
            } else if let priority, priority > 0 {
                parts.append("priority \(priority)")
            }
            for anchor in [assignee, project, cycle] {
                if let label = anchor?.label, !label.isEmpty { parts.append(label) }
            }
            let marks = (labels ?? []) + (tags ?? [])
            let names = marks.map(\.label).filter { !$0.isEmpty }
            if !names.isEmpty { parts.append(names.joined(separator: ", ")) }
            return parts.joined(separator: " · ")
        }
    }

    public struct CandidateLink: Decodable, Sendable {
        public let repo: String
        public let issueId: String
        public let identifier: String
        // number + head arrived with the review controls; older snapshots
        // decode with nil and the merge gate verifies the live head.
        public let number: Int?
        public let head: String?
    }

    public struct ExternalSession: Decodable, Identifiable, Sendable {
        public let agent: String
        public let sessionID: String?
        public let workspace: String?
        public let label: String?
        public let preview: String?
        public let observedAt: Date?
        public let scoped: Bool

        public var id: String { "\(agent)\u{0}\(sessionID ?? label ?? workspace ?? "")" }

        private enum CodingKeys: String, CodingKey {
            case agent, workspace, label, preview, scoped
            case sessionID = "session_id"
            case observedAt = "observed_at"
        }
    }

    public struct Worker: Decodable, Identifiable, Sendable {
        public let id: String
        public let identity: String
        public let agent: String
        public let provider: String
        public let health: String
        public let roles: [String]
        public let repos: [String]
        public let capacity: Int
        public let active: Int
        public let remainingPercent: Int?
        public let resetsAt: Date?
        public let pausedUntil: Date?
        public let fresh: Bool
    }

    /// Read-only operations rollup from the local watch checkpoint, ledger and
    /// run store. Older snapshots omit this field entirely.
    public struct Operations: Decodable, Sendable {
        public struct Source: Decodable, Sendable {
            public let present: Bool
            public let observedAt: Date?
            public let stale: Bool
        }

        public struct Sources: Decodable, Sendable {
            public let watch: Source
            public let ledger: Source
            public let runs: Source
        }

        public struct Queue: Decodable, Sendable {
            public let depth: Int
            public let oldestAgeSeconds: Int64?
        }

        public struct Outcomes: Decodable, Sendable {
            public let total: Int
            public let completed: Int
            public let failed: Int
            public let cancelled: Int
            public let executing: Int
            public let other: Int
        }

        public struct Reports: Decodable, Sendable {
            public let available: Int
            public let missing: Int
        }

        public struct Latency: Decodable, Sendable {
            public let samples: Int
            public let medianSeconds: Double?
            public let p95Seconds: Double?
        }

        public struct Utilization: Decodable, Sendable {
            public let active: Int
            public let capacity: Int
            public let percent: Double?
            public let freshWorkers: Int
            public let totalWorkers: Int
        }

        public struct Cost: Decodable, Sendable {
            public let observedUsd: Double?
            public let knownRuns: Int
            public let unknownRuns: Int
        }

        public let windowSeconds: Int
        public let staleAfterSeconds: Int
        public let sources: Sources
        public let stale: Bool
        public let queue: Queue
        public let activeClaims: Int
        public let distinctPrs: Int
        public let runs: Outcomes
        public let reports: Reports
        public let latency: Latency
        public let utilization: Utilization?
        public let observedCost: Cost
    }

    /// VCTO automation rollup (recent verified merges, held claims, pauses)
    /// from the local ledger journal. Older snapshots omit it entirely.
    public struct Automation: Decodable, Sendable {
        public struct Merge: Decodable, Sendable, Identifiable {
            public let repo: String
            public let pr: Int
            public let mergeCommit: String
            public let at: Date
            public var id: String { "\(repo)#\(pr)" }
        }

        public struct HeldClaims: Decodable, Sendable, Identifiable {
            public let worker: String
            public let held: Int
            public let oldestAgeSeconds: Int64?
            public var id: String { worker }
        }

        public struct Pause: Decodable, Sendable, Identifiable {
            public let scope: String
            public let target: String
            public let reason: String
            public let until: Date
            public var id: String { "\(scope)\u{0}\(target)" }
        }

        public let merges: [Merge]
        public let heldClaims: [HeldClaims]
        public let pauses: [Pause]
    }

    public let schemaVersion: Int
    public let generatedAt: Date
    public let sources: Sources
    public let openPrs: [PullRequest]
    public let inReview: [Issue]
    public let inProgress: [Issue]
    public let completedLast24h: Int
    public let cached: Bool?
    public let candidateLinks: [CandidateLink]?
    public let activeRepo: String?
    public let activeSource: String?
    public let enrolledRepos: [String]?
    public let enrolledTeams: [String]?
    public let workers: [Worker]?
    public let externalSessions: [ExternalSession]?
    public let operations: Operations?
    public let automation: Automation?

    private enum CodingKeys: String, CodingKey {
        case schemaVersion, generatedAt, sources, openPrs, inReview, inProgress, cached, candidateLinks, activeRepo, activeSource, enrolledRepos, enrolledTeams, workers, externalSessions, operations, automation
        case completedLast24h = "completedLast24H"
    }

    public static func decode(_ data: Data) throws -> Snapshot {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        struct Version: Decodable { let schemaVersion: Int }
        let version = try decoder.decode(Version.self, from: data).schemaVersion
        guard version == 1 else { throw SnapshotError.unsupportedVersion(version) }
        let snapshot = try decoder.decode(Snapshot.self, from: data)
        guard snapshot.completedLast24h >= 0 else { throw SnapshotError.invalidCounts }
        return snapshot
    }

    /// The RFC3339 decoding shared by every Temper document (fractional
    /// seconds optional).
    static func dateDecodingStrategy() -> JSONDecoder.DateDecodingStrategy {
        .custom { decoder in
            let value = try decoder.singleValueContainer()
            let text = try value.decode(String.self)
            let fractional = ISO8601DateFormatter()
            fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
            guard let date = fractional.date(from: text) ?? ISO8601DateFormatter().date(from: text) else {
                throw DecodingError.dataCorruptedError(in: value, debugDescription: "Expected an RFC3339 timestamp")
            }
            return date
        }
    }

    public var repositories: [String] {
        var names: [String: String] = [:]
        for repo in (enrolledRepos ?? []) + openPrs.map(\.repo) + (candidateLinks ?? []).map(\.repo) {
            if names[repo.lowercased()] == nil { names[repo.lowercased()] = repo }
        }
        return names.values.sorted()
    }

    public func pullRequests(in repo: String?) -> [PullRequest] {
        guard let repo else { return openPrs }
        return openPrs.filter { $0.repo.caseInsensitiveCompare(repo) == .orderedSame }
    }

    public func issues(_ issues: [Issue], in repo: String?) -> [Issue] {
        guard let repo else { return issues }
        let ids = Set((candidateLinks ?? []).filter { $0.repo.caseInsensitiveCompare(repo) == .orderedSame }.map(\.issueId))
        return issues.filter { ids.contains($0.id) }
    }

    public func identifier(for issue: Issue) -> String? {
        candidateLinks?.first { $0.issueId == issue.id }?.identifier
    }

    /// One row per enrolled or observed repository with an open-PR count.
    public struct RepoSummary: Equatable, Sendable {
        public let name: String
        public let openPRCount: Int
    }

    public func repoSummaries() -> [RepoSummary] {
        repositories.map { name in
            RepoSummary(name: name, openPRCount: pullRequests(in: name).count)
        }
    }

    public func openPRCount(for repo: String) -> Int {
        pullRequests(in: repo).count
    }

    /// Fleet-wide counts when no repository filter is applied.
    public var fleetOpenPRCount: Int { openPrs.count }
    public var fleetInReviewCount: Int { inReview.count }
    public var fleetInProgressCount: Int { inProgress.count }

    public func workers(for repo: String?) -> [Worker] {
        guard let repo, let workers else { return workers ?? [] }
        return workers.filter { worker in
            worker.repos.contains { $0.caseInsensitiveCompare(repo) == .orderedSame }
        }
    }
}
