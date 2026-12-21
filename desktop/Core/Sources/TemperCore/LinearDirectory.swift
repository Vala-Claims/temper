import Foundation

/// LinearDirectory is `temper vcto linear directory`: teams and members by
/// the name Linear shows, with the UUID kept as the identifier the write
/// commands still require.
public struct LinearDirectory: Decodable, Sendable, Equatable {
    public struct Party: Decodable, Identifiable, Hashable, Sendable {
        public let id: String
        public let name: String
        public let key: String?
        public let email: String?

        public init(id: String, name: String, key: String? = nil, email: String? = nil) {
            self.id = id
            self.name = name
            self.key = key
            self.email = email
        }

        public var label: String {
            if let key, !key.isEmpty { return "\(name) (\(key))" }
            return name
        }
    }

    public let teams: [Party]
    public let members: [Party]

    public init(teams: [Party], members: [Party]) {
        self.teams = teams
        self.members = members
    }
}
