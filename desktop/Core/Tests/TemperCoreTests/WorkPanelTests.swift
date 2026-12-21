import XCTest

@testable import TemperCore

final class WorkPanelTests: XCTestCase {
    func testClaimsDecodeWithUnknownHeldSince() throws {
        let claims = try DispatchClaim.decodeList(Data("""
        [
          {"repo": "sample/app", "role": "build", "job": "j-1", "worker": "cursor",
           "held": true, "lease_until": "2026-11-23T20:00:00Z", "held_since": "2026-11-23T19:00:00Z", "held_since_known": true},
          {"repo": "sample/app", "role": "build", "job": "j-0", "worker": "codex",
           "held": false, "outcome": "completed:r-1", "lease_until": "2026-11-23T18:00:00Z", "held_since_known": false}
        ]
        """.utf8))
        XCTAssertEqual(claims.count, 2)
        XCTAssertTrue(claims[0].held)
        XCTAssertNotNil(claims[0].heldSince)
        XCTAssertFalse(claims[1].held)
        XCTAssertEqual(claims[1].outcome, "completed:r-1")
        XCTAssertNil(claims[1].heldSince, "pre-migration claim: held-since unknown, never guessed")
    }

    func testRunsListDecodeGoFieldNames() throws {
        let runs = try RunSummary.decodeList(Data("""
        [
          {"ID": "r-1", "Goal": "Fix payouts", "State": "completed", "Agent": "claude-code",
           "Provider": "anthropic", "Model": "claude-sonnet-5", "Workspace": "/tmp/ws",
           "Archived": false, "CreatedAt": "2026-11-23T10:00:00Z", "UpdatedAt": "2026-11-23T10:05:00Z"}
        ]
        """.utf8))
        XCTAssertEqual(runs.count, 1)
        XCTAssertEqual(runs[0].id, "r-1")
        XCTAssertEqual(runs[0].state, "completed")
        XCTAssertEqual(runs[0].agent, "claude-code")
    }

    func testEmptyListsDecode() throws {
        XCTAssertEqual(try DispatchClaim.decodeList(Data("[]".utf8)).count, 0)
        XCTAssertEqual(try RunSummary.decodeList(Data("[]".utf8)).count, 0)
    }
}
