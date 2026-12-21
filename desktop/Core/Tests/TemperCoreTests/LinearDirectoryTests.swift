import Foundation
import Testing
@testable import TemperCore

@Test func linearDirectoryDecodesNamedParties() throws {
    let json = """
    {"teams":[{"id":"team-1","name":"Vala","key":"VAL"}],
     "members":[{"id":"user-1","name":"Ada","email":"ada@example.com"}]}
    """
    let directory = try JSONDecoder().decode(LinearDirectory.self, from: Data(json.utf8))
    #expect(directory.teams.first?.label == "Vala (VAL)")
    #expect(directory.members.first?.label == "Ada")
    #expect(directory.members.first?.id == "user-1")
}
