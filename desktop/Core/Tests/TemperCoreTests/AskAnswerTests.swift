import XCTest

@testable import TemperCore

final class AskAnswerTests: XCTestCase {
    func testDecodeWithCaveatsAndFacts() throws {
        let doc = try AskAnswer.decode(Data("""
        {"question": "what is paused?", "facts": {"repo": "demo/api", "backlog_total": 3,
          "completed_24h": 1, "open_prs": 2, "in_review": 1, "in_progress": 2,
          "paused": ["cursor is paused until 2099-01-01T00:00:00Z (reason: deploy window)"],
          "held_claims": [], "recent_runs": ["r-1 · completed · fix"]},
         "answer": "cursor is paused … (per the ledger pause row)",
         "provider": "ollama", "model": "qwen3:4b",
         "caveats": ["no cached observation for this enrollment"]}
        """.utf8))
        XCTAssertEqual(doc.caveats?.count, 1)
        XCTAssertEqual(doc.facts.paused?.first?.contains("deploy window"), true)
        XCTAssertEqual(doc.facts.backlogTotal, 3)
        XCTAssertEqual(doc.provider, "ollama")
        XCTAssertEqual(doc.model, "qwen3:4b")
    }

    func testMinimalDocumentDecodes() throws {
        let doc = try AskAnswer.decode(Data("""
        {"question": "q", "facts": {}, "answer": "a", "provider": "p", "model": "m"}
        """.utf8))
        XCTAssertNil(doc.caveats)
        XCTAssertNil(doc.facts.backlogTotal)
        XCTAssertEqual(doc.answer, "a")
    }
}
