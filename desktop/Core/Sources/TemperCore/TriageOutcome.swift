import Foundation

/// TriageOutcome decodes `temper vcto triage ISSUE ...` preview or apply output.
public struct TriageOutcome: Decodable, Sendable {
    public let issue: String
    public let repository: String
    public let owner: String
    public let priority: Int
    public let todoState: String?
    public let cycle: String?
    public let expectedUpdatedAt: Date
    public let blockers: [String]
    public let applied: Bool?

    private enum CodingKeys: String, CodingKey {
        case issue, repository, owner, priority, blockers, applied
        case todoState = "todo_state"
        case cycle
        case expectedUpdatedAt = "expected_updated_at"
    }

    public static func decode(_ data: Data) throws -> TriageOutcome {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode(TriageOutcome.self, from: data)
    }

    public var expectedUpdatedAtRaw: String {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.string(from: expectedUpdatedAt)
    }
}