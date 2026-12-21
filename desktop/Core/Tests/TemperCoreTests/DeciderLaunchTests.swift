import Foundation
import Testing
@testable import TemperCore

@Test func deciderServeArgumentsUseTheURLHostAndPort() {
    let args = DeciderLaunch.serveArguments(
        checkpoint: "StrandsAgents/strands-decider-2B-qwen3.5-v1-2610",
        serveURL: "http://127.0.0.1:8377"
    )
    #expect(args == [
        "serve",
        "StrandsAgents/strands-decider-2B-qwen3.5-v1-2610",
        "--host", "127.0.0.1",
        "--port", "8377",
        "--device", "mlx",
    ])
}

@Test func huggingFaceHubCacheFollowsThePackageDefault() {
    let home = URL(fileURLWithPath: "/Users/example", isDirectory: true)
    let hub = DeciderLaunch.hubDirectory(home: home)
    #expect(hub.path == "/Users/example/.cache/huggingface/hub")
    let overridden = DeciderLaunch.hubDirectory(home: home, environment: ["HF_HOME": "/var/hf"])
    #expect(overridden.path == "/var/hf/hub")
    #expect(DeciderLaunch.repoFolder("StrandsAgents/strands-decider-2B-qwen3.5-v1-2610")
        == "models--StrandsAgents--strands-decider-2B-qwen3.5-v1-2610")
}

@Test func weightsReadyRequiresASafetensorsSnapshot() throws {
    let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
    let snapshot = root
        .appendingPathComponent(DeciderLaunch.repoFolder("Org/model"), isDirectory: true)
        .appendingPathComponent("snapshots/main", isDirectory: true)
    try FileManager.default.createDirectory(at: snapshot, withIntermediateDirectories: true)
    #expect(DeciderLaunch.weightsReady(hub: root, repoID: "Org/model") == false)
    try Data().write(to: snapshot.appendingPathComponent("head.safetensors"))
    #expect(DeciderLaunch.weightsReady(hub: root, repoID: "Org/model") == true)
    try? FileManager.default.removeItem(at: root)
}
