import XCTest

@testable import TemperCore

final class DeciderStatusTests: XCTestCase {
    private func decode(_ json: String) throws -> DeciderStatus {
        try JSONDecoder().decode(DeciderStatus.self, from: Data(json.utf8))
    }

    func testRunningStateDecodesFullDocument() throws {
        let json = """
        {
          "enabled": true,
          "reachable": true,
          "status": "ok",
          "model": "strands-decider-2B",
          "checkpoint": "StrandsAgents/strands-decider-2B-qwen3.5-v1-2610",
          "checkpoint_matches": true,
          "base_model": "Qwen3.5-2B-Base",
          "device": "mlx",
          "calibration": 1.37
        }
        """
        let status = try decode(json)
        XCTAssertEqual(status.state, .running)
        XCTAssertEqual(status.detail, "mlx · StrandsAgents/strands-decider-2B-qwen3.5-v1-2610")
        XCTAssertEqual(status.calibration, 1.37)
        XCTAssertTrue(status.checkpointMatches ?? false)
    }

    func testDisabledStateHidesServerFields() throws {
        let status = try decode("""
        {"enabled": false, "reachable": false, "reason": "no vcto.decider configuration"}
        """)
        XCTAssertEqual(status.state, .disabled)
        XCTAssertEqual(status.detail, "no vcto.decider configuration")
    }

    func testUnreachableStateCarriesReason() throws {
        let status = try decode("""
        {"enabled": true, "reachable": false, "reason": "decider server did not answer: connection refused"}
        """)
        XCTAssertEqual(status.state, .unreachable)
        XCTAssertEqual(status.detail, "decider server did not answer: connection refused")
    }

    func testPartialDocumentReadsAsUnknown() throws {
        // An older CLI that never wrote the field, or a truncated document:
        // unknown, never a fabricated state.
        let status = try decode("""
        {"status": "ok", "checkpoint": "c"}
        """)
        XCTAssertEqual(status.state, .unknown)
        XCTAssertNil(status.detail)
    }

    func testRunningWithoutDetailShowsNoPlaceholder() throws {
        let status = try decode("""
        {"enabled": true, "reachable": true}
        """)
        XCTAssertEqual(status.state, .running)
        XCTAssertNil(status.detail)
    }

    func testEmptyDocumentReadsAsUnknown() throws {
        let status = try decode("{}")
        XCTAssertEqual(status.state, .unknown)
    }

    // Produce→consume: the exact JSON the Go CLI emits for each state
    // decodes cleanly; older-bundle documents decode without failing.
    func testGoProducerShapesDecode() throws {
        let goDocuments: [(String, DeciderStatus.State, Bool)] = [
            ("""
            {"enabled": true, "reachable": false, "reason": "decider server did not answer: Get \\"http://127.0.0.1:8377/health\\": dial tcp 127.0.0.1:8377: connect: connection refused"}
            """, .unreachable, true),
            ("""
            {"enabled": false, "reachable": false, "reason": "no vcto.decider configuration"}
            """, .disabled, true),
            ("""
            {"enabled": true, "reachable": true, "status": "ok", "checkpoint": "c", "checkpoint_matches": false, "device": "cpu", "calibration": 1}
            """, .running, true),
            ("""
            {"enabled": true, "reachable": true}
            """, .running, false),
        ]
        for (json, wantState, wantDetail) in goDocuments {
            let status = try decode(json)
            XCTAssertEqual(status.state, wantState)
            if wantDetail {
                XCTAssertNotNil(status.detail)
            } else {
                XCTAssertNil(status.detail)
            }
        }
    }
}
