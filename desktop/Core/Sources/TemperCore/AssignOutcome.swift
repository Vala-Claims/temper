import Foundation

/// AssignOutcome decodes `temper vcto assign ISSUE ...` output — the preview
/// (with its expected_updated_at for the confirm step, blockers, and the
/// derived goal) plus, in apply mode, the launched run. Decoded minimally:
/// decider blocks and other fields render as the raw JSON evidence; the
/// panel never needs a decoder for every field of a display-only document.
public struct AssignOutcome: Decodable, Sendable {
    public struct Preview: Decodable, Sendable {
        public let issue: String
        public let goal: String
        public let expectedUpdatedAt: Date
        public let blockers: [String]
    }

    public struct Launch: Decodable, Sendable {
        public let runId: String?
        public let state: String?
    }

    public let preview: Preview
    public let launch: Launch?

    private enum CodingKeys: String, CodingKey {
        case preview, launch
        case issue = "issue"
        case goal = "goal"
        case expectedUpdatedAt = "expected_updated_at"
        case blockers = "blockers"
        case runId = "run_id"
        case state = "state"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let p = try c.nestedContainer(keyedBy: CodingKeys.self, forKey: .preview)
        self.preview = Preview(
            issue: try p.decode(String.self, forKey: .issue),
            goal: try p.decode(String.self, forKey: .goal),
            expectedUpdatedAt: try p.decode(Date.self, forKey: .expectedUpdatedAt),
            blockers: try p.decode([String].self, forKey: .blockers))
        if c.contains(.launch) {
            let l = try c.nestedContainer(keyedBy: CodingKeys.self, forKey: .launch)
            self.launch = Launch(runId: try l.decodeIfPresent(String.self, forKey: .runId),
                                 state: try l.decodeIfPresent(String.self, forKey: .state))
        } else {
            self.launch = nil
        }
    }

    public static func decode(_ data: Data) throws -> AssignOutcome {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode(AssignOutcome.self, from: data)
    }

    /// The RFC3339 instant the confirm step replays as
    /// --expected-updated-at.
    public var expectedUpdatedAtRaw: String {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.string(from: preview.expectedUpdatedAt)
    }
}
