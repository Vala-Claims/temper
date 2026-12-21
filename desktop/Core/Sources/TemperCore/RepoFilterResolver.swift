import Foundation

/// RepoFilterResolver picks the dashboard repository filter after a snapshot reload.
public enum RepoFilterResolver {
    public static let allRepositoriesToken = "*"

    /// `savedFilter` is nil when never set, `*` for All repositories, else a repo name.
    public static func resolve(
        repositoryNames: [String],
        enrolledRepos: [String]?,
        activeRepo: String?,
        savedFilter: String?,
        currentSelection: String?
    ) -> String? {
        func contains(_ name: String) -> Bool {
            repositoryNames.contains { $0.caseInsensitiveCompare(name) == .orderedSame }
        }
        func canonical(_ name: String) -> String? {
            repositoryNames.first { $0.caseInsensitiveCompare(name) == .orderedSame }
        }

        if let currentSelection, contains(currentSelection) {
            return currentSelection
        }

        switch savedFilter {
        case allRepositoriesToken:
            return nil
        case let token?:
            return canonical(token)
        case nil:
            if let enrolled = enrolledRepos, enrolled.count == 1, let one = canonical(enrolled[0]) {
                return one
            }
            if repositoryNames.count == 1 {
                return repositoryNames[0]
            }
            if let active = activeRepo, let one = canonical(active) {
                return one
            }
            return nil
        }
    }
}