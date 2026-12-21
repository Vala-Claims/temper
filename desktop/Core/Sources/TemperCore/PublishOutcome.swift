import Foundation

/// PublishOutcome decodes `temper vcto publish` success JSON (`PublishedPR`).
public struct PublishOutcome: Decodable, Sendable {
    public let runId: String
    public let repo: String
    public let branch: String
    public let pr: Int
    public let head: String
    public let url: String?
    public let state: String

    private enum CodingKeys: String, CodingKey {
        case repo, branch, pr, head, url, state
        case runId = "run_id"
    }

    public static func decode(_ data: Data) throws -> PublishOutcome {
        let decoder = JSONDecoder()
        return try decoder.decode(PublishOutcome.self, from: data)
    }
}