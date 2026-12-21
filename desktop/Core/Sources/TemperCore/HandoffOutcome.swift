import Foundation

/// HandoffOutcome decodes `temper vcto handoff ISSUE ...` output: the PR
/// handoff document with its expected_updated_at (replayed verbatim by
/// --apply) and state. The CLI enforces the gates itself — wrong status,
/// wrong assignee, wrong head all exit non-zero with the refusal on stderr,
/// which the panel renders verbatim; this decoder only needs the replay
/// timestamp and the state the preview reached.
public struct HandoffOutcome: Decodable, Sendable {
    public let issue: String
    public let pr: Int
    public let url: String?
    public let expectedUpdatedAt: Date
    public let state: String

    private enum CodingKeys: String, CodingKey {
        case issue, pr, url, state
        case expectedUpdatedAt = "expected_updated_at"
    }

    public static func decode(_ data: Data) throws -> HandoffOutcome {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode(HandoffOutcome.self, from: data)
    }

    public var expectedUpdatedAtRaw: String {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.string(from: expectedUpdatedAt)
    }
}
