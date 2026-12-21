import Foundation
import Testing
@testable import TemperCore

@Test func triagePreviewDecodesBlockersAndTimestamp() throws {
    let json = """
    {"issue":"VAL-42","repository":"Sample/app","owner":"00000000-0000-4000-8000-000000000001",
     "priority":1,"todo_state":"Todo","cycle":"cycle-1",
     "expected_updated_at":"2026-11-18T02:00:00.123Z","blockers":["missing acceptance criteria"]}
    """
    let plan = try TriageOutcome.decode(Data(json.utf8))
    #expect(plan.blockers.count == 1)
    #expect(plan.todoState == "Todo")
    #expect(plan.applied == nil)
}
