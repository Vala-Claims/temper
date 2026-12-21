import Foundation

/// InventoryWorker is one row of the dispatch worker inventory, the list
/// assign chooses from.
public struct InventoryWorker: Decodable, Identifiable, Equatable, Sendable {
    public let id: String
    public let agent: String
    public let provider: String

    public init(id: String, agent: String, provider: String) {
        self.id = id
        self.agent = agent
        self.provider = provider
    }
}

public enum WorkerInventoryFile {
    public static func load(from data: Data) throws -> [InventoryWorker] {
        struct File: Decodable { let workers: [InventoryWorker] }
        return try JSONDecoder().decode(File.self, from: data).workers
    }
}

/// AssignModelCatalog is the model list for a worker's agent. The ids are
/// the ones the launch path already treats as real.
public enum AssignModelCatalog {
    public static func models(forAgent agent: String) -> [String] {
        switch agent.lowercased() {
        case "cursor":
            return ["composer-2.5", "gpt-5.3-codex", "claude-sonnet-5-thinking-high", "claude-opus-5-1m"]
        case "codex":
            return ["gpt-5.3-codex"]
        case "claude-code", "claude":
            return ["claude-sonnet-4-6", "claude-sonnet-5"]
        case "opencode":
            return ["ollama-cloud/kimi-k2.7-code", "anthropic/claude-sonnet-5", "anthropic/claude-opus-5", "anthropic/claude-fable-5"]
        case "omp":
            return ["ollama-cloud/kimi-k2.7-code", "claude-opus-5", "claude-sonnet-5", "gpt-5.2"]
        case "muse":
            return ["muse-spark-1.3", "muse-wonder-1.0", "muse-wonder-full-1.0", "muse-ember-1.0", "muse-spark-1.2"]
        default:
            return []
        }
    }

    /// Model selected when the operator picks that worker.
    public static func defaultModel(forAgent agent: String) -> String {
        switch agent.lowercased() {
        case "cursor":
            return "composer-2.5"
        case "claude-code", "claude":
            return "claude-sonnet-4-6"
        case "opencode", "omp":
            return "ollama-cloud/kimi-k2.7-code"
        case "muse":
            return "muse-spark-1.3"
        default:
            return models(forAgent: agent).first ?? ""
        }
    }

    /// Cursor models outside composer-* and gpt-* bill the add-on cap Temper cannot read.
    public static func cursorBillsAddOn(agent: String, model: String) -> Bool {
        guard agent.lowercased() == "cursor" else { return false }
        let model = model.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if model.isEmpty { return false }
        return !model.hasPrefix("composer-") && !model.hasPrefix("gpt-")
    }
}
