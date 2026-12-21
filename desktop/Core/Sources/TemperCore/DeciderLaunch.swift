import Foundation

/// DeciderLaunch is the local `strands-decider serve` invocation. The package
/// downloads checkpoints with `snapshot_download` and no `cache_dir`, so the
/// weights land in the Hugging Face hub cache (`~/.cache/huggingface/hub`,
/// or `HF_HUB_CACHE` / `HF_HOME` / `XDG_CACHE_HOME` when those are set).
public enum DeciderLaunch {
    public static let defaultPort = "8377"
    public static let defaultDevice = "mlx"

    public static func serveArguments(checkpoint: String, serveURL: String, device: String = defaultDevice) -> [String] {
        ["serve", checkpoint, "--host", host(serveURL), "--port", port(serveURL), "--device", device]
    }

    public static func host(_ urlString: String) -> String {
        URL(string: urlString)?.host ?? "127.0.0.1"
    }

    public static func port(_ urlString: String) -> String {
        if let port = URL(string: urlString)?.port { return String(port) }
        return defaultPort
    }

    /// Hub directory `huggingface_hub` uses when no cache_dir is passed.
    public static func hubDirectory(home: URL, environment: [String: String] = [:]) -> URL {
        if let cache = nonEmpty(environment["HF_HUB_CACHE"]) {
            return URL(fileURLWithPath: cache, isDirectory: true)
        }
        if let legacy = nonEmpty(environment["HUGGINGFACE_HUB_CACHE"]) {
            return URL(fileURLWithPath: legacy, isDirectory: true)
        }
        if let hfHome = nonEmpty(environment["HF_HOME"]) {
            return URL(fileURLWithPath: hfHome, isDirectory: true).appendingPathComponent("hub", isDirectory: true)
        }
        let root: URL
        if let xdg = nonEmpty(environment["XDG_CACHE_HOME"]) {
            root = URL(fileURLWithPath: xdg, isDirectory: true)
        } else {
            root = home.appendingPathComponent(".cache", isDirectory: true)
        }
        return root.appendingPathComponent("huggingface", isDirectory: true).appendingPathComponent("hub", isDirectory: true)
    }

    public static func repoFolder(_ repoID: String) -> String {
        "models--" + repoID.replacingOccurrences(of: "/", with: "--")
    }

    /// A snapshot counts as present when it contains weight files. An empty
    /// snapshots directory is a download still in progress.
    public static func weightsReady(hub: URL, repoID: String, fileManager: FileManager = .default) -> Bool {
        let snapshots = hub
            .appendingPathComponent(repoFolder(repoID), isDirectory: true)
            .appendingPathComponent("snapshots", isDirectory: true)
        guard let revisions = try? fileManager.contentsOfDirectory(
            at: snapshots,
            includingPropertiesForKeys: [.isDirectoryKey],
            options: [.skipsHiddenFiles]
        ) else {
            return false
        }
        for revision in revisions {
            let files = (try? fileManager.contentsOfDirectory(at: revision, includingPropertiesForKeys: nil)) ?? []
            if files.contains(where: { $0.pathExtension == "safetensors" }) {
                return true
            }
        }
        return false
    }

    private static func nonEmpty(_ value: String?) -> String? {
        guard let value, !value.trimmingCharacters(in: .whitespaces).isEmpty else { return nil }
        return value
    }
}
