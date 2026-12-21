import Testing
@testable import TemperCore

@Test func singleEnrolledRepoDefaultsToDetail() {
    let got = RepoFilterResolver.resolve(
        repositoryNames: ["Sample/app"],
        enrolledRepos: ["Sample/app"],
        activeRepo: "Sample/app",
        savedFilter: nil,
        currentSelection: nil)
    #expect(got == "Sample/app")
}

@Test func explicitAllRepositoriesWins() {
    let got = RepoFilterResolver.resolve(
        repositoryNames: ["Sample/app", "demo/web"],
        enrolledRepos: ["Sample/app"],
        activeRepo: "Sample/app",
        savedFilter: RepoFilterResolver.allRepositoriesToken,
        currentSelection: nil)
    #expect(got == nil)
}

@Test func savedRepoRestoredWhenStillPresent() {
    let got = RepoFilterResolver.resolve(
        repositoryNames: ["demo/api", "demo/web"],
        enrolledRepos: ["demo/api", "demo/web"],
        activeRepo: "demo/api",
        savedFilter: "demo/web",
        currentSelection: nil)
    #expect(got == "demo/web")
}