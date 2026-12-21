import Foundation

/// MonitoredRepository is one GitHub repository the dashboard syncs, plus the
/// local checkout used for occupancy, assign, and review.
public struct MonitoredRepository: Codable, Equatable, Identifiable, Sendable {
    public let name: String
    public let path: String

    public var id: String { name.lowercased() }

    public init(name: String, path: String) {
        self.name = name
        self.path = path
    }
}

public enum MonitoredRepositoryStore {
    /// `owner/repo`. The same shape `vcto sync --repo` accepts.
    public static func isValidName(_ name: String) -> Bool {
        name.wholeMatch(of: /^[A-Za-z0-9-]+\/[A-Za-z0-9_.-]+$/) != nil
    }

    public static func normalized(_ rows: [MonitoredRepository]) -> [MonitoredRepository] {
        var seen = Set<String>()
        var out: [MonitoredRepository] = []
        for row in rows {
            let name = row.name.trimmingCharacters(in: .whitespacesAndNewlines)
            let path = row.path.trimmingCharacters(in: .whitespacesAndNewlines)
            guard isValidName(name) else { continue }
            guard seen.insert(name.lowercased()).inserted else { continue }
            out.append(MonitoredRepository(name: name, path: path))
        }
        return out
    }

    public static func load(from url: URL) -> [MonitoredRepository] {
        guard let data = try? Data(contentsOf: url),
              let rows = try? JSONDecoder().decode([MonitoredRepository].self, from: data) else {
            return []
        }
        return normalized(rows)
    }

    public static func save(_ rows: [MonitoredRepository], to url: URL) throws {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        let data = try encoder.encode(normalized(rows))
        try data.write(to: url, options: .atomic)
    }
}

public enum GitHubRemoteURL {
    /// Owner and repo from a GitHub `origin` URL. Other hosts return nil.
    public static func ownerRepo(from remote: String) -> String? {
        var text = remote.trimmingCharacters(in: .whitespacesAndNewlines)
        if text.lowercased().hasSuffix(".git") {
            text.removeLast(4)
        }
        guard let range = text.range(of: "github.com", options: .caseInsensitive) else { return nil }
        let rest = text[range.upperBound...].drop(while: { $0 == ":" || $0 == "/" })
        let parts = rest.split(separator: "/", omittingEmptySubsequences: true)
        guard parts.count >= 2 else { return nil }
        let name = "\(parts[0])/\(parts[1])"
        guard MonitoredRepositoryStore.isValidName(name) else { return nil }
        return name
    }
}
