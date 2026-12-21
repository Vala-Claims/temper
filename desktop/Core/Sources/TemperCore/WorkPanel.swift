import Foundation

/// DispatchClaim is one durable reservation row — `temper vcto dispatch
/// claims` element, the single ledger-held truth about which job holds
/// which worker. Held claims consume capacity; finished claims stay for
/// deduplication. heldSince is nil for claims written before the ledger
/// recorded creation timestamps — unknown, never guessed.
public struct DispatchClaim: Decodable, Identifiable, Sendable {
    public let repo: String
    public let role: String
    public let job: String
    public let worker: String
    public let held: Bool
    public let outcome: String?
    public let leaseUntil: Date
    public let heldSince: Date?
    public let heldSinceKnown: Bool

    /// The natural key spans repo+role+job: the journal's own uniqueness.
    public var id: String { "\(repo)\u{0}\(role)\u{0}\(job)" }

    private enum CodingKeys: String, CodingKey {
        case repo, role, job, worker, held, outcome
        case leaseUntil = "lease_until"
        case heldSince = "held_since"
        case heldSinceKnown = "held_since_known"
    }

    public static func decodeList(_ data: Data) throws -> [DispatchClaim] {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode([DispatchClaim].self, from: data)
    }
}

/// RunSummary is one recent run — `temper vcto runs list` element.
public struct RunSummary: Decodable, Identifiable, Sendable {
    public let id: String
    public let goal: String
    public let state: String
    public let agent: String
    public let provider: String
    public let model: String
    public let createdAt: Date?
    /// Follow-up prompts queued but not yet injected (from the run journal).
    public let pendingPrompts: Int?
    /// Newest typed-but-unsent operator prompt, restored after a restart.
    public let draft: String?

    private enum CodingKeys: String, CodingKey {
        case id = "ID"
        case goal = "Goal"
        case state = "State"
        case agent = "Agent"
        case provider = "Provider"
        case model = "Model"
        case createdAt = "CreatedAt"
        case pendingPrompts = "pending_prompts"
        case draft = "draft"
    }

    public static func decodeList(_ data: Data) throws -> [RunSummary] {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode([RunSummary].self, from: data)
    }
}

/// OccupancyReport is the JSON envelope from `temper vcto workers probe`.
public struct OccupancyReport: Decodable, Sendable {
    public let observedAt: Date?
    public let checkout: String?
    public let externalSessions: [Snapshot.ExternalSession]

    private enum CodingKeys: String, CodingKey {
        case checkout
        case observedAt = "observed_at"
        case externalSessions = "external_sessions"
    }

    public static func decode(_ data: Data) throws -> OccupancyReport {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode(OccupancyReport.self, from: data)
    }
}
