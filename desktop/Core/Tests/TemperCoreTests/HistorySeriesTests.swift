import XCTest

@testable import TemperCore

final class HistorySeriesTests: XCTestCase {
    private func decode(_ json: String) throws -> HistorySeries {
        try HistorySeries.decode(Data(json.utf8))
    }

    private let twoPointSeries = """
    {
      "window": "48h0m0s",
      "enrolled_repos": ["sample/app"],
      "enrolled_teams": ["9f1c-uuid"],
      "series": [
        {"generated_at": "2026-11-22T10:00:00Z", "open_prs": 3, "in_review": 2, "in_progress": 4,
         "completed_24h": 1, "backlog_total": 12, "open_prs_by_repo": {"sample/app": 3},
         "review_ids": ["u-1", "u-2"], "backlog_ids": ["u-1", "u-3"]},
        {"generated_at": "2026-11-22T22:00:00Z", "open_prs": 1, "in_review": 1, "in_progress": 3,
         "completed_24h": 4, "backlog_total": 9, "new_24h": 2, "new_ids": ["u-9", "u-8"]}
      ]
    }
    """

    func testSeriesDecodesWithNullableNew24h() throws {
        let doc = try decode(twoPointSeries)
        XCTAssertEqual(doc.window, "48h0m0s")
        XCTAssertEqual(doc.enrolledTeams, ["9f1c-uuid"])
        XCTAssertEqual(doc.series.count, 2)
        XCTAssertNil(doc.series[0].new24h, "missing new_24h stays unknowable, not zero")
        XCTAssertEqual(doc.series[1].new24h, 2)
        XCTAssertEqual(doc.series[0].backlogTotal, 12)
        XCTAssertEqual(doc.series[0].openPrsByRepo?["sample/app"], 3)
        XCTAssertEqual(doc.series[1].generatedAt.timeIntervalSince(doc.series[0].generatedAt), 43200, accuracy: 1)
    }

    func testEmptySeriesDecodesHonestly() throws {
        let doc = try decode("""
        {"window": "7d0m0s", "enrolled_repos": ["a/b"], "enrolled_teams": ["t"], "series": []}
        """)
        XCTAssertEqual(doc.series.count, 0)
        XCTAssertEqual(doc.window, "7d0m0s")
    }

    func testMissingEnrolledTeamsStillDecodes() throws {
        // An older CLI's --history output before the field existed: optional
        // on both ends, never a decode failure.
        let doc = try decode("""
        {"window": "48h0m0s", "series": [{"generated_at": "2026-11-22T10:00:00Z", "open_prs": 0,
          "in_review": 0, "in_progress": 0, "completed_24h": 0, "backlog_total": 0}]}
        """)
        XCTAssertNil(doc.enrolledRepos)
        XCTAssertNil(doc.enrolledTeams)
        XCTAssertEqual(doc.series.count, 1)
    }

    func testMalformedFactFailsLoudly() {
        XCTAssertThrowsError(try decode("""
        {"window": "48h0m0s", "series": [{"generated_at": "not-a-date", "open_prs": 0,
          "in_review": 0, "in_progress": 0, "completed_24h": 0, "backlog_total": 0}]}
        """))
    }
}
