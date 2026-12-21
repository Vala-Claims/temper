import Foundation
import Testing
@testable import TemperCore

@Test func publishResultDecodesPRMetadata() throws {
    let json = """
    {"run_id":"r-1","repo":"sample/app","branch":"temper/VAL-42-r-1","pr":99,
     "head":"abc123def456","url":"https://github.com/Sample/app/pull/99","state":"open"}
    """
    let out = try PublishOutcome.decode(Data(json.utf8))
    #expect(out.pr == 99)
    #expect(out.head == "abc123def456")
}