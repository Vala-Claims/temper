import Foundation

/// Decodes `temper vcto dispatch` preview output: the chosen worker (if any)
/// and the per-worker eligibility checks.
public struct DispatchDecision: Decodable, Sendable {
    public let state: String
    public let selected: DispatchRoute?
    public let checks: [DispatchCheck]
    public let decider: DispatchDeciderAdvisory?

    public static func decode(_ data: Data) throws -> DispatchDecision {
        let decoder = JSONDecoder()
        return try decoder.decode(DispatchDecision.self, from: data)
    }
}

public struct DispatchRoute: Decodable, Sendable {
    public let worker: String
    public let agent: String
    public let provider: String
}

public struct DispatchCheck: Decodable, Sendable, Identifiable {
    public let worker: String
    public let reason: String
    public var id: String { worker }
}

public struct DispatchDeciderAdvisory: Decodable, Sendable {
    public let worker: String?
    public let reason: String?
}
