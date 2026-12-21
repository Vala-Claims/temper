import Foundation

/// FactoryPause is one active pause as `temper vcto pause list` reports it.
/// Until is always in the future for rows in the list — the CLI clears
/// expired rows on read — so a row in the list is a row that binds.
public struct FactoryPause: Decodable, Sendable {
    public let scope: String
    public let target: String
    public let until: Date
    public let reason: String
    public let createdBy: String?
    public let createdAt: Date?

    private enum CodingKeys: String, CodingKey {
        case scope, target, until, reason
        case createdBy = "created_by"
        case createdAt = "created_at"
    }

    public static func decodeList(_ data: Data) throws -> [FactoryPause] {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = Snapshot.dateDecodingStrategy()
        return try decoder.decode([FactoryPause].self, from: data)
    }

    /// The factory-level pause row, if one is active.
    public static func factoryRow(in pauses: [FactoryPause]) -> FactoryPause? {
        pauses.first { $0.scope == "factory" }
    }
}
