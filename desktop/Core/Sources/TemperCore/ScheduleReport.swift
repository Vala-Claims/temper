import Foundation

/// Decodes `temper vcto schedule` output: a per-repo rollup of merge/notify/skip actions.
public struct ScheduleReport: Decodable, Sendable {
    public let repo: String
    public let mode: String
    public let prs: [SchedulePRReport]

    public static func decode(_ data: Data) throws -> ScheduleReport {
        let decoder = JSONDecoder()
        return try decoder.decode(ScheduleReport.self, from: data)
    }
}

public struct SchedulePRReport: Decodable, Sendable, Identifiable {
    public let number: Int
    public let head: String
    public let action: String
    public let state: String?
    public let blockers: [String]?
    public let permalink: String?
    public let mergeCommit: String?
    public let error: String?

    public var id: Int { number }

    private enum CodingKeys: String, CodingKey {
        case number, head, action, state, blockers, permalink, error
        case mergeCommit = "merge_commit"
    }
}
