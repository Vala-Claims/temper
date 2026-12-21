import Foundation

/// Display fields from a single conductor pass.
public struct ConductorReport: Sendable {
    public let observedAt: String
    public let repo: String
    public let openPRs: String
    public let inReview: String
    public let inProgress: String
    public let activeWorkers: String
    /// `triage=N` from the sweep stage; "-" when the stage is off.
    public let triage: String
    /// Review provider selected by quota-aware dispatch; "-" when the stage is off.
    public let reviewProvider: String
    /// Remaining quota percent for the selected provider, if reported.
    public let reviewQuota: String?
    /// Whether review dispatch was enabled in this pass.
    public let reviewEnabled: Bool

    public init(observedAt: String, repo: String, openPRs: String, inReview: String, inProgress: String, activeWorkers: String, triage: String, reviewProvider: String = "-", reviewQuota: String? = nil, reviewEnabled: Bool = false) {
        self.observedAt = observedAt
        self.repo = repo
        self.openPRs = openPRs
        self.inReview = inReview
        self.inProgress = inProgress
        self.activeWorkers = activeWorkers
        self.triage = triage
        self.reviewProvider = reviewProvider
        self.reviewQuota = reviewQuota
        self.reviewEnabled = reviewEnabled
    }

    /// Human-readable banner segment for the remote header: e.g. "review via ollama-cloud (84%) → spark (fallback)" .
    /// Returns nil when the review stage is not present in the report.
    public var reviewBanner: String? {
        guard reviewEnabled else { return nil }
        let provider = reviewProvider.isEmpty ? "-" : reviewProvider
        if provider == "spark" {
            if let q = reviewQuota { return "review via spark (fallback, \(q)%)" }
            return "review via spark (fallback)"
        }
        if let q = reviewQuota {
            return "review via \(provider) (\(q)%) → spark (fallback)"
        }
        return "review via \(provider)"
    }

    /// Decode only the versioned --once --json contract. An incompatible
    /// response is not a reason to run the command again: it may have applied.
    public static func decode(_ data: Data) -> ConductorReport? {
        struct Wire: Decodable {
            let schemaVersion: Int
            let observedAt: String
            let repo: String
            let openPrs, inReview, inProgress, activeWorkers: Int
            let triageEnabled: Bool
            let triageFound: Int
            let reviewEnabled: Bool?
            let reviewProvider: String?
            let reviewQuota: Int?
        }
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        guard let wire = try? decoder.decode(Wire.self, from: data), wire.schemaVersion == 1,
              !wire.repo.isEmpty, !wire.observedAt.isEmpty,
              [wire.openPrs, wire.inReview, wire.inProgress, wire.activeWorkers, wire.triageFound].allSatisfy({ $0 >= 0 })
        else { return nil }
        let quota: String? = wire.reviewQuota.map { String($0) }
        let provider: String
        let enabled = wire.reviewEnabled ?? false
        if enabled {
            provider = wire.reviewProvider ?? "spark"
        } else {
            provider = "-"
        }
        return ConductorReport(observedAt: wire.observedAt, repo: wire.repo,
                               openPRs: String(wire.openPrs), inReview: String(wire.inReview),
                               inProgress: String(wire.inProgress), activeWorkers: String(wire.activeWorkers),
                               triage: wire.triageEnabled ? String(wire.triageFound) : "-",
                               reviewProvider: provider, reviewQuota: quota, reviewEnabled: enabled)
    }

    /// Legacy text output from older CLI builds.
    public static func parse(_ data: Data) -> ConductorReport? {
        for raw in String(decoding: data, as: UTF8.self).split(separator: "\n") {
            let parts = raw.split(separator: " ", omittingEmptySubsequences: true)
            guard parts.first == "conductor", parts.count > 2 else { continue }
            var fields: [String: String] = [:]
            for pair in parts.dropFirst(2) {
                guard let eq = pair.firstIndex(of: "=") else { continue }
                fields[String(pair[..<eq])] = String(pair[pair.index(after: eq)...])
            }
            guard let repo = fields["repo"] else { continue }
            let reviewProvider = fields["review_provider"] ?? "-"
            let reviewQuota = fields["review_quota"]
            let reviewEnabled = fields["review_provider"] != nil || fields["review_enabled"] != nil
            return ConductorReport(
                observedAt: String(parts[1]),
                repo: repo,
                openPRs: fields["prs"] ?? "-",
                inReview: fields["review"] ?? "-",
                inProgress: fields["progress"] ?? "-",
                activeWorkers: fields["workers"] ?? "-",
                triage: fields["triage"] ?? "-",
                reviewProvider: reviewProvider,
                reviewQuota: reviewQuota,
                reviewEnabled: reviewEnabled
            )
        }
        return nil
    }
}
