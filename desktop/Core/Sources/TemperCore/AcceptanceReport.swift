import Foundation

/// Decodes `temper vcto acceptance` output: a read-only bundle check.
public struct AcceptanceReport: Decodable, Sendable {
    public let issue: String
    public let evidenceComplete: Bool
    public let blockers: [String]

    public static func decode(_ data: Data) throws -> AcceptanceReport {
        let decoder = JSONDecoder()
        return try decoder.decode(AcceptanceReport.self, from: data)
    }

    private enum CodingKeys: String, CodingKey {
        case issue, blockers
        case evidenceComplete = "evidence_complete"
    }
}

/// Decodes `temper vcto acceptance close` output.
public struct ClosureReport: Decodable, Sendable {
    public let issue: String
    public let issueUUID: String?
    public let team: String
    public let repository: String
    public let owner: String
    public let doneState: String?
    public let evidenceSummary: String
    public let expectedUpdatedAt: Date?
    public let blockers: [String]
    public let state: String
    public let commentPosted: Bool

    public static func decode(_ data: Data) throws -> ClosureReport {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode(ClosureReport.self, from: data)
    }

    private enum CodingKeys: String, CodingKey {
        case issue, team, repository, owner, state, blockers
        case issueUUID = "issue_uuid"
        case doneState = "done_state"
        case evidenceSummary = "evidence_summary"
        case expectedUpdatedAt = "expected_updated_at"
        case commentPosted = "comment_posted"
    }
}
