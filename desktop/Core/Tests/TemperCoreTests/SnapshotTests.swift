import Foundation
import Testing
@testable import TemperCore

private func fixture(_ rows: String = "[]", links: String = "[]", version: Int = 1) -> Data {
    Data("""
    {"schema_version":\(version),"generated_at":"2026-11-18T02:00:00.123Z",
     "sources":{"github_observed_at":"2026-11-18T01:59:00Z","linear_observed_at":"2026-11-18T02:00:00Z"},
     "open_prs":\(rows),"in_review":[{"id":"uuid","title":"Review","state_changed_at":"2026-11-18T01:58:00Z"}],
     "in_progress":[],"completed_last_24h":3,"cached":true,"candidate_links":\(links)}
    """.utf8)
}

@Test func populatedSnapshotScopesCandidateLinks() throws {
    let snapshot = try Snapshot.decode(fixture(
        #"[{"repo":"demo/api","number":7,"title":"One","state":"draft"},{"repo":"demo/web","number":7,"title":"Two","state":"open"}]"#,
        links: #"[{"repo":"demo/api","number":7,"issue_id":"uuid","identifier":"DEMO-42"}]"#
    ))
    #expect(snapshot.cached == true)
    #expect(snapshot.repositories == ["demo/api", "demo/web"])
    #expect(snapshot.pullRequests(in: "demo/web").map(\.title) == ["Two"])
    #expect(snapshot.issues(snapshot.inReview, in: "demo/web").isEmpty)
    #expect(snapshot.issues(snapshot.inReview, in: "demo/api").map(\.id) == ["uuid"])
    #expect(snapshot.completedLast24h == 3)
    #expect(snapshot.openPrs[0].url?.absoluteString == "https://github.com/demo/api/pull/7")
}

@Test func freshnessUsesObservationNotRenderTime() throws {
    let snapshot = try Snapshot.decode(fixture())
    let now = try #require(ISO8601DateFormatter().date(from: "2026-11-18T02:14:00Z"))
    #expect(snapshot.sources.freshness(at: now) == .fresh)
    #expect(snapshot.sources.freshness(at: now.addingTimeInterval(61)) == .stale)
    #expect(snapshot.sources.freshness(at: now.addingTimeInterval(-900)) == .unknown)
    #expect(snapshot.openPrs.isEmpty)
}

@Test func externalSessionsDecode() throws {
    let json = """
    {"schema_version":1,"generated_at":"2026-11-18T02:00:00Z",
     "sources":{"github_observed_at":"2026-11-18T01:59:00Z","linear_observed_at":"2026-11-18T02:00:00Z"},
     "open_prs":[],"in_review":[],"in_progress":[],"completed_last_24h":0,
     "external_sessions":[{"agent":"cursor","session_id":"x","workspace":"/tmp/p","scoped":true}]}
    """
    let snapshot = try Snapshot.decode(Data(json.utf8))
    #expect(snapshot.externalSessions?.count == 1)
    #expect(snapshot.externalSessions?.first?.agent == "cursor")
    #expect(snapshot.externalSessions?.first?.scoped == true)
}

@Test func automationSectionDecodesAndOlderSnapshotsOmitIt() throws {
    var data = try #require(JSONSerialization.jsonObject(with: fixture()) as? [String: Any])
    data["automation"] = [
        "merges": [["repo": "demo/api", "pr": 7, "merge_commit": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "at": "2026-11-18T01:00:00Z"]],
        "held_claims": [["worker": "spark-omp", "held": 2, "oldest_age_seconds": 600]],
        "pauses": [["scope": "factory", "target": "demo/api", "reason": "deploy freeze", "until": "2026-11-18T03:00:00Z"]],
    ]
    let raw = try JSONSerialization.data(withJSONObject: data)
    let snapshot = try Snapshot.decode(raw)
    let automation = try #require(snapshot.automation)
    #expect(automation.merges.first?.id == "demo/api#7")
    #expect(automation.merges.first?.mergeCommit.hasPrefix("eeee") == true)
    #expect(automation.heldClaims.first?.worker == "spark-omp")
    #expect(automation.heldClaims.first?.oldestAgeSeconds == 600)
    #expect(automation.pauses.first?.reason == "deploy freeze")
    let legacy = try Snapshot.decode(fixture())
    #expect(legacy.automation == nil)
}

@Test func malformedAndUnsupportedSnapshotsFail() throws {
    #expect(throws: SnapshotError.unsupportedVersion(2)) { try Snapshot.decode(fixture(version: 2)) }
    #expect(throws: (any Error).self) { try Snapshot.decode(Data("{}".utf8)) }
    let unsafe = try Snapshot.decode(fixture(#"[{"repo":"demo/..","number":7,"title":"Bad","state":"open"}]"#))
    #expect(unsafe.openPrs.first?.url == nil)
}

@Test func enrolledRepositoriesRemainVisibleWithoutOpenPRs() throws {
    var data = try #require(JSONSerialization.jsonObject(with: fixture()) as? [String: Any])
    data["active_repo"] = "Sample/app"
    data["enrolled_repos"] = ["Sample/app", "demo/web"]
    data["open_prs"] = [["repo": "sample/app", "number": 8, "title": "Eight", "state": "open"]]
    let snapshot = try Snapshot.decode(JSONSerialization.data(withJSONObject: data))
    #expect(snapshot.activeRepo == "Sample/app")
    #expect(snapshot.repositories == ["Sample/app", "demo/web"])
    #expect(snapshot.pullRequests(in: "Sample/app").count == 1)
    #expect(snapshot.pullRequests(in: "demo/web").isEmpty)
}

@Test func issueMetadataDecodesLabelsProjectAndPriority() throws {
    var data = try #require(JSONSerialization.jsonObject(with: fixture()) as? [String: Any])
    data["in_review"] = [[
        "id": "uuid",
        "title": "Review",
        "state_changed_at": "2026-11-18T01:58:00Z",
        "priority": 2,
        "priority_name": "High",
        "assignee": ["id": "user-1", "name": "Ada"],
        "project": ["name": "Claims"],
        "cycle": ["name": "Cycle 12"],
        "labels": [["name": "bug"]],
        "tags": [["name": "customer"]],
    ]]
    let snapshot = try Snapshot.decode(JSONSerialization.data(withJSONObject: data))
    let issue = try #require(snapshot.inReview.first)
    #expect(issue.metadataLine(identifier: "VAL-1") == "VAL-1 · High · Ada · Claims · Cycle 12 · bug, customer")
}

@Test func repoSummariesCountOpenPRsPerRepo() throws {
    let snapshot = try Snapshot.decode(fixture(
        #"[{"repo":"demo/api","number":7,"title":"One","state":"draft"},{"repo":"demo/web","number":7,"title":"Two","state":"open"}]"#,
        links: #"[{"repo":"demo/api","number":7,"issue_id":"uuid","identifier":"DEMO-42"}]"#
    ))
    let summaries = snapshot.repoSummaries()
    #expect(summaries.count == 2)
    #expect(summaries.first { $0.name == "demo/api" }?.openPRCount == 1)
    #expect(summaries.first { $0.name == "demo/web" }?.openPRCount == 1)
    #expect(snapshot.fleetOpenPRCount == 2)
}

@Test func operationsMetricsDecodeAndOlderSnapshotsStayCompatible() throws {
    let older = try Snapshot.decode(fixture())
    #expect(older.operations == nil)

    let json = """
    {"schema_version":1,"generated_at":"2026-11-18T02:00:00Z",
     "sources":{"github_observed_at":"2026-11-18T01:59:00Z","linear_observed_at":"2026-11-18T02:00:00Z"},
     "open_prs":[],"in_review":[],"in_progress":[],"completed_last_24h":0,
     "operations":{
       "window_seconds":172800,"stale_after_seconds":900,
       "sources":{
         "watch":{"present":true,"observed_at":"2026-11-18T01:59:00Z","stale":false},
         "ledger":{"present":true,"stale":true},
         "runs":{"present":false,"stale":false}},
       "stale":true,
       "queue":{"depth":2,"oldest_age_seconds":125},
       "active_claims":1,"distinct_prs":3,
       "runs":{"total":4,"completed":2,"failed":1,"cancelled":0,"executing":1,"other":0},
       "reports":{"available":1,"missing":1},
       "latency":{"samples":3,"median_seconds":30.5,"p95_seconds":60},
       "utilization":{"active":2,"capacity":5,"percent":40,"fresh_workers":4,"total_workers":5},
       "observed_cost":{"observed_usd":1.25,"known_runs":1,"unknown_runs":3}
     }}
    """
    let snapshot = try Snapshot.decode(Data(json.utf8))
    let ops = try #require(snapshot.operations)
    #expect(ops.windowSeconds == 172800)
    #expect(ops.staleAfterSeconds == 900)
    #expect(ops.stale == true)
    #expect(ops.queue.depth == 2)
    #expect(ops.queue.oldestAgeSeconds == 125)
    #expect(ops.activeClaims == 1)
    #expect(ops.distinctPrs == 3)
    #expect(ops.runs.total == 4)
    #expect(ops.runs.executing == 1)
    #expect(ops.reports.available == 1)
    #expect(ops.reports.missing == 1)
    #expect(ops.latency.samples == 3)
    #expect(ops.latency.medianSeconds == 30.5)
    #expect(ops.latency.p95Seconds == 60)
    #expect(ops.sources.watch.present == true)
    #expect(ops.sources.watch.stale == false)
    #expect(ops.sources.ledger.stale == true)
    #expect(ops.sources.runs.present == false)
    #expect(ops.utilization?.percent == 40)
    #expect(ops.utilization?.freshWorkers == 4)
    #expect(ops.observedCost.observedUsd == 1.25)
    #expect(ops.observedCost.knownRuns == 1)
    #expect(ops.observedCost.unknownRuns == 3)

    let unknownCostJSON = json.replacingOccurrences(of: "\"observed_cost\":{\"observed_usd\":1.25,\"known_runs\":1,\"unknown_runs\":3}", with: "\"observed_cost\":{\"known_runs\":0,\"unknown_runs\":4}")
    let unknown = try Snapshot.decode(Data(unknownCostJSON.utf8))
    #expect(unknown.operations?.observedCost.observedUsd == nil)
    #expect(unknown.operations?.observedCost.unknownRuns == 4)
}
