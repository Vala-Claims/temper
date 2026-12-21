import XCTest

@testable import TemperCore

final class FactoryPauseTests: XCTestCase {
    private let listJSON = """
    [
      {"scope": "worker", "target": "cursor", "until": "2026-11-23T18:00:00Z",
       "reason": "deploy window", "created_by": "jc", "created_at": "2026-11-23T12:00:00Z"},
      {"scope": "factory", "target": "factory", "until": "2026-11-24T08:00:00Z",
       "reason": "hold the line", "created_by": "jc", "created_at": "2026-11-23T12:05:00Z"}
    ]
    """

    func testDecodeListAndFindFactoryRow() throws {
        let rows = try FactoryPause.decodeList(Data(listJSON.utf8))
        XCTAssertEqual(rows.count, 2)
        let factory = try XCTUnwrap(FactoryPause.factoryRow(in: rows))
        XCTAssertEqual(factory.reason, "hold the line")
        XCTAssertEqual(factory.target, "factory")
        XCTAssertEqual(factory.createdBy, "jc")
    }

    func testEmptyListDecodesHonestly() throws {
        XCTAssertEqual(try FactoryPause.decodeList(Data("[]".utf8)).count, 0)
        XCTAssertNil(FactoryPause.factoryRow(in: try FactoryPause.decodeList(Data("[]".utf8))))
    }

    func testMalformedRowFailsLoudly() {
        XCTAssertThrowsError(try FactoryPause.decodeList(Data("""
        [{"scope": "worker", "until": "not-a-date", "reason": "r"}]
        """.utf8)))
    }

    func testMissingOperatorFieldsStayOptional() throws {
        let rows = try FactoryPause.decodeList(Data("""
        [{"scope": "factory", "target": "factory", "until": "2026-11-24T08:00:00Z", "reason": "hold"}]
        """.utf8))
        XCTAssertNil(rows[0].createdBy)
        XCTAssertEqual(rows.count, 1)
    }
}
