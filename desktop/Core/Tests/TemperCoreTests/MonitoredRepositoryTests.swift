import Foundation
import Testing
@testable import TemperCore

@Test func gitHubRemoteURLReadsOwnerAndRepo() {
    #expect(GitHubRemoteURL.ownerRepo(from: "https://github.com/Sample/app.git") == "Sample/app")
    #expect(GitHubRemoteURL.ownerRepo(from: "git@github.com:Sample/app.git") == "Sample/app")
    #expect(GitHubRemoteURL.ownerRepo(from: "ssh://git@github.com/Sample/app") == "Sample/app")
    #expect(GitHubRemoteURL.ownerRepo(from: "https://gitlab.com/Sample/app.git") == nil)
}

@Test func monitoredRepositoryStoreDropsInvalidAndDuplicateNames() throws {
    let url = FileManager.default.temporaryDirectory.appendingPathComponent("repos-\(UUID().uuidString).json")
    defer { try? FileManager.default.removeItem(at: url) }
    try MonitoredRepositoryStore.save([
        MonitoredRepository(name: " Sample/app ", path: " /Users/user/p/vala "),
        MonitoredRepository(name: "sample/app", path: "/elsewhere"),
        MonitoredRepository(name: "not a repo", path: "/tmp"),
    ], to: url)
    let loaded = MonitoredRepositoryStore.load(from: url)
    #expect(loaded == [MonitoredRepository(name: "Sample/app", path: "/Users/user/p/vala")])
}
