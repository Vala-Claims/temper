import Foundation

/// Decodes `temper vcto target` output: the active repository and how it was chosen.
public struct VCTOTarget: Decodable, Sendable {
    public let activeRepo: String
    public let source: String
    public let mode: String

    public static func decode(_ data: Data) throws -> VCTOTarget {
        let decoder = JSONDecoder()
        return try decoder.decode(VCTOTarget.self, from: data)
    }

    private enum CodingKeys: String, CodingKey {
        case activeRepo = "active_repo"
        case source, mode
    }
}
