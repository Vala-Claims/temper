import Foundation

/// VCTOPaths is the dashboard's canonical store under the user config tree,
/// aligned with Temper CLI config (`~/.config/temper/`).
public enum VCTOPaths {
    public static let directoryName = "vcto"
    public static let snapshotFileName = "dashboard-snapshot.json"
    public static let ledgerFileName = "vcto.db"
    public static let repositoriesFileName = "repositories.json"
    public static let workersInventoryFileName = "workers.json"
    public static let prWatchFileName = "pr-watch.json"
    public static let dashboardLogFileName = "dashboard.log"
    public static let temperConfigFileName = "temper.yaml"

    /// Temper CLI user config root: `~/.config/temper` (or `$XDG_CONFIG_HOME/temper`).
    public static var temperConfigRootURL: URL {
        let home = FileManager.default.homeDirectoryForCurrentUser
        if let xdg = ProcessInfo.processInfo.environment["XDG_CONFIG_HOME"], !xdg.isEmpty {
            return URL(fileURLWithPath: xdg, isDirectory: true).appendingPathComponent("temper", isDirectory: true)
        }
        return home.appendingPathComponent(".config/temper", isDirectory: true)
    }

    /// Canonical temper.yaml for dashboard-driven CLI writes (`config.userPaths` default).
    public static var temperConfigURL: URL {
        temperConfigRootURL.appendingPathComponent(temperConfigFileName, isDirectory: false)
    }

    public static var temperConfigPath: String { temperConfigURL.path }

    /// Base directory: `~/.config/temper/vcto` (or `$XDG_CONFIG_HOME/temper/vcto`).
    public static var directoryURL: URL {
        temperConfigRootURL.appendingPathComponent(directoryName, isDirectory: true)
    }

    public static var dashboardSnapshotURL: URL {
        directoryURL.appendingPathComponent(snapshotFileName, isDirectory: false)
    }

    public static var ledgerURL: URL {
        directoryURL.appendingPathComponent(ledgerFileName, isDirectory: false)
    }

    /// Monitored GitHub repositories: name plus local checkout.
    public static var repositoriesURL: URL {
        directoryURL.appendingPathComponent(repositoriesFileName, isDirectory: false)
    }

    /// Default dispatch worker inventory. The dashboard creates this file.
    public static var workersInventoryURL: URL {
        directoryURL.appendingPathComponent(workersInventoryFileName, isDirectory: false)
    }

    /// Headless PR watcher checkpoint, when present in the shared config tree.
    public static var prWatchURL: URL {
        directoryURL.appendingPathComponent(prWatchFileName, isDirectory: false)
    }

    /// Append-only record of dashboard CLI invocations.
    public static var dashboardLogURL: URL {
        directoryURL.appendingPathComponent(dashboardLogFileName, isDirectory: false)
    }

    public static var ledgerPath: String { ledgerURL.path }

    /// Optional Tailscale-only remote VCTO base URL (e.g. http://runner.tailnet:8089).
    /// Stored in UserDefaults; validated as http + Tailscale hostname, loopback denied.
    public static var remoteVCTOBaseURLString: String? {
        get {
            let raw = UserDefaults.standard.string(forKey: RemoteVCTOConfig.defaultsKey)
            guard let raw, !raw.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return nil }
            return RemoteVCTOConfig.normalizedValidated(raw)
        }
        set {
            if let v = newValue, let norm = RemoteVCTOConfig.normalizedValidated(v) {
                UserDefaults.standard.set(norm, forKey: RemoteVCTOConfig.defaultsKey)
            } else if newValue == nil || newValue?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == true {
                UserDefaults.standard.removeObject(forKey: RemoteVCTOConfig.defaultsKey)
            }
        }
    }

    public static var remoteVCTOBaseURL: URL? {
        guard let s = remoteVCTOBaseURLString else { return nil }
        return URL(string: s)
    }

    /// Ensures the vcto home directory exists; returns false if creation failed.
    @discardableResult
    public static func ensureDirectory() -> Bool {
        do {
            try FileManager.default.createDirectory(at: directoryURL, withIntermediateDirectories: true)
            return true
        } catch {
            return false
        }
    }

    /// Creates an empty temper.yaml when missing so decider configure can persist outside a git checkout.
    @discardableResult
    public static func ensureTemperConfigFile() -> Bool {
        if FileManager.default.fileExists(atPath: temperConfigPath) {
            return true
        }
        do {
            try FileManager.default.createDirectory(at: temperConfigRootURL, withIntermediateDirectories: true)
            try "{}\n".write(to: temperConfigURL, atomically: true, encoding: .utf8)
            return true
        } catch {
            return false
        }
    }
}