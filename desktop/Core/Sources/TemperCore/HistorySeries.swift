import Foundation

/// HistoryFact is one stored history row — `temper vcto sync --history`
/// series element, mirroring `vcto.SnapshotFact` exactly. Counts mirror the
/// live snapshot's definitions so a history point and a live view compare
/// without translation. `new24h` is nil when the row's new-issue count was
/// unknowable (an observed issue lacked a creation timestamp).
///
/// Decoding uses explicit snake_case keys (Foundation's convertFromSnakeCase
/// mishandles digit-leading segments like completed_24h). A history fact is
/// structurally incomparable field-for-field by slices alone, so consumers
/// compare counts, not whole structs.
public struct HistoryFact: Decodable, Sendable {
    public let generatedAt: Date
    public let openPrs: Int
    public let inReview: Int
    public let inProgress: Int
    public let completed24h: Int
    public let backlogTotal: Int
    public let new24h: Int?
    public let cycle: String?
    public let openPrsByRepo: [String: Int]?
    public let reviewIds: [String]?
    public let progressIds: [String]?
    public let completedIds: [String]?
    public let backlogIds: [String]?
    public let newIds: [String]?
    public let workers: [Snapshot.Worker]?

    private enum CodingKeys: String, CodingKey {
        case generatedAt = "generated_at"
        case openPrs = "open_prs"
        case inReview = "in_review"
        case inProgress = "in_progress"
        case completed24h = "completed_24h"
        case backlogTotal = "backlog_total"
        case new24h = "new_24h"
        case cycle
        case openPrsByRepo = "open_prs_by_repo"
        case reviewIds = "review_ids"
        case progressIds = "progress_ids"
        case completedIds = "completed_ids"
        case backlogIds = "backlog_ids"
        case newIds = "new_ids"
        case workers
    }
}

/// HistorySeries is the `temper vcto sync --history` document: stored facts
/// oldest → newest inside the requested window. Enrolled scope is optional
/// on both ends — an older CLI's --history output predates the fields, and
/// the dashboard renders what it can.
public struct HistorySeries: Decodable, Sendable {
    public let window: String
    public let enrolledRepos: [String]?
    public let enrolledTeams: [String]?
    public let series: [HistoryFact]

    private enum CodingKeys: String, CodingKey {
        case window
        case enrolledRepos = "enrolled_repos"
        case enrolledTeams = "enrolled_teams"
        case series
    }

    public static func decode(_ data: Data) throws -> HistorySeries {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode(HistorySeries.self, from: data)
    }
}
