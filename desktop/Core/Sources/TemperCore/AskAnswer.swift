import Foundation

/// AskAnswer decodes `temper vcto ask QUESTION` output: the deterministic
/// fact projection, the model's answer over it, and which provider/model
/// produced it. The pane renders the caveat list prominently — an ask whose
/// sources were unreadable never looks like a complete answer.
public struct AskAnswer: Decodable, Sendable {
    public struct AskFacts: Decodable, Sendable {
        public let repo: String?
        public let paused: [String]?
        public let heldClaims: [String]?
        public let recentRuns: [String]?
        public let backlogTotal: Int?
        public let completed24h: Int?
        public let openPrs: Int?
        public let inReview: Int?
        public let inProgress: Int?

        private enum CodingKeys: String, CodingKey {
            case repo, paused
            case heldClaims = "held_claims"
            case recentRuns = "recent_runs"
            case backlogTotal = "backlog_total"
            case completed24h = "completed_24h"
            case openPrs = "open_prs"
            case inReview = "in_review"
            case inProgress = "in_progress"
        }
    }

    public let question: String
    public let facts: AskFacts
    public let answer: String
    public let provider: String
    public let model: String
    public let caveats: [String]?

    public static func decode(_ data: Data) throws -> AskAnswer {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode(AskAnswer.self, from: data)
    }
}
