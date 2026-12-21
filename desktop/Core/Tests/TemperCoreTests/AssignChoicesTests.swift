import Foundation
import Testing
@testable import TemperCore

@Test func workerInventoryLoadsIds() throws {
    let json = """
    {"workers":[{"id":"cursor","agent":"cursor","provider":"cursor","health":"ready"}]}
    """
    let rows = try WorkerInventoryFile.load(from: Data(json.utf8))
    #expect(rows == [InventoryWorker(id: "cursor", agent: "cursor", provider: "cursor")])
}

@Test func assignModelsFollowTheAgent() {
    #expect(AssignModelCatalog.defaultModel(forAgent: "cursor") == "composer-2.5")
    #expect(AssignModelCatalog.defaultModel(forAgent: "claude-code") == "claude-sonnet-4-6")
    #expect(AssignModelCatalog.defaultModel(forAgent: "opencode") == "ollama-cloud/kimi-k2.7-code")
    #expect(AssignModelCatalog.defaultModel(forAgent: "omp") == "ollama-cloud/kimi-k2.7-code")
    #expect(AssignModelCatalog.defaultModel(forAgent: "muse") == "muse-spark-1.3")
    #expect(AssignModelCatalog.models(forAgent: "codex") == ["gpt-5.3-codex"])
    #expect(AssignModelCatalog.models(forAgent: "muse").contains("muse-spark-1.3"))
    #expect(AssignModelCatalog.cursorBillsAddOn(agent: "cursor", model: "composer-2.5") == false)
    #expect(AssignModelCatalog.cursorBillsAddOn(agent: "cursor", model: "claude-sonnet-5-thinking-high") == true)
    #expect(AssignModelCatalog.cursorBillsAddOn(agent: "codex", model: "claude-sonnet-5") == false)
}
