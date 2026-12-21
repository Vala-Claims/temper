import XCTest

@testable import TemperCore

final class AssignOutcomeTests: XCTestCase {
    private let previewJSON = """
    {
      "preview": {
        "issue": "DEV-100",
        "repository": "Sample/app",
        "owner": "owner-uuid",
        "title": "Fix totals",
        "goal": "Fix totals\\n\\nFix the ledger mismatch",
        "expected_updated_at": "2026-11-23T12:00:00.123Z",
        "blockers": ["missing explicit acceptance criteria"]
      }
    }
    """

    func testPreviewDecodesWithBlockersAndTimestamp() throws {
        let outcome = try AssignOutcome.decode(Data(previewJSON.utf8))
        XCTAssertEqual(outcome.preview.blockers, ["missing explicit acceptance criteria"])
        XCTAssertFalse(outcome.preview.goal.isEmpty)
        XCTAssertNil(outcome.launch)
        XCTAssertEqual(outcome.expectedUpdatedAtRaw, "2026-11-23T12:00:00.123Z")
    }

    func testApplyResultCarriesLaunchRunID() throws {
        let outcome = try AssignOutcome.decode(Data("""
        {"preview": {"issue": "VAL-1", "goal": "g", "expected_updated_at": "2026-11-23T12:00:00Z", "blockers": []},
         "launch": {"decision": {"state": "selected"}, "run_id": "run-9", "state": "completed"}}
        """.utf8))
        XCTAssertEqual(outcome.launch?.runId, "run-9")
        XCTAssertEqual(outcome.preview.blockers.count, 0)
        XCTAssertEqual(outcome.expectedUpdatedAtRaw, "2026-11-23T12:00:00.000Z")
    }

    func testMalformedPreviewFailsLoudly() {
        XCTAssertThrowsError(try AssignOutcome.decode(Data("""
        {"preview": {"issue": "VAL-1", "blockers": []}}
        """.utf8)))
    }
}
