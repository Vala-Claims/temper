import XCTest

@testable import TemperCore

final class HandoffOutcomeTests: XCTestCase {
    func testPreviewDecodesForApplyReplay() throws {
        let outcome = try HandoffOutcome.decode(Data("""
        {"issue": "DEV-887", "repository": "Sample/app", "pr": 2576,
         "head": "abc123", "url": "https://github.com/Sample/app/pull/2576",
         "expected_updated_at": "2026-11-23T12:00:00.456Z",
         "state": "blocked: assignee differs from configured owner"}
        """.utf8))
        XCTAssertEqual(outcome.issue, "DEV-887")
        XCTAssertEqual(outcome.pr, 2576)
        XCTAssertEqual(outcome.state, "blocked: assignee differs from configured owner")
        XCTAssertEqual(outcome.expectedUpdatedAtRaw, "2026-11-23T12:00:00.456Z")
    }

    func testURLStayOptionalAndMalformedDateFails() throws {
        let outcome = try HandoffOutcome.decode(Data("""
        {"issue": "VAL-1", "pr": 2, "expected_updated_at": "2026-11-23T12:00:00Z", "state": "linked"}
        """.utf8))
        XCTAssertNil(outcome.url)
        XCTAssertEqual(outcome.state, "linked")
        XCTAssertThrowsError(try HandoffOutcome.decode(Data("""
        {"issue": "VAL-1", "pr": 2, "expected_updated_at": "yesterday", "state": "linked"}
        """.utf8)))
    }
}
