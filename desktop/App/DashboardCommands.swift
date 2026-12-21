import SwiftUI
import TemperCore

extension FactoryDashboard {
    /// The dashboard logs panel actions only, never connector authorization output.
    func panelRun(path: String, args: [String], cwd: String?) async -> (stdout: Data?, stderr: String, ok: Bool, log: String) {
        VCTOPaths.ensureDirectory()
        let cli = TemperCLI(path: path, profile: DashboardPreferences.linearProfile, ledger: VCTOPaths.ledgerPath)
        let result = await cli.run(args, cwd: cwd)
        let record = DashboardLog.record(at: .now, args: [path] + cli.arguments(args), exitCode: result.exitCode,
                                         stdout: String(decoding: result.stdout ?? Data(), as: UTF8.self), stderr: result.stderr)
        DashboardLogStore.append(record)
        return (result.stdout, result.stderr, result.ok, record)
    }

    func panelRun(path: String, args: [String]) async -> (stdout: Data?, stderr: String, ok: Bool, log: String) {
        await panelRun(path: path, args: args, cwd: panelWorkingDirectory)
    }

    /// Checkout used for git-relative CLI work (assign, runs, review).
    var panelWorkingDirectory: String? {
        let configured = DashboardPreferences.checkoutPath(matching: repo).trimmingCharacters(in: .whitespacesAndNewlines)
        if !configured.isEmpty, FileManager.default.fileExists(atPath: configured) {
            return configured
        }
        if let parent = watchedURL?.deletingLastPathComponent().path,
           FileManager.default.fileExists(atPath: parent),
           parent != VCTOPaths.directoryURL.path {
            return parent
        }
        return nil
    }

    func trimStderr(_ stderr: String) -> String {
        stderr.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}

/// DashboardLogStore appends formatted records to the vcto dashboard log.
enum DashboardLogStore {
    static func append(_ record: String) {
        guard VCTOPaths.ensureDirectory() else { return }
        let url = VCTOPaths.dashboardLogURL
        let text = record + "\n\n"
        if FileManager.default.fileExists(atPath: url.path),
           let handle = try? FileHandle(forWritingTo: url) {
            defer { try? handle.close() }
            _ = try? handle.seekToEnd()
            try? handle.write(contentsOf: Data(text.utf8))
            return
        }
        try? text.write(to: url, atomically: true, encoding: .utf8)
    }
}

/// cliUnknownFlag reports Cobra-style "unknown flag" parse errors from the temper CLI.
func cliUnknownFlag(_ stderr: String, flag: String) -> Bool {
    let s = stderr.lowercased()
    return s.contains("unknown flag") && s.contains(flag.lowercased())
}

/// temperPath locates the temper CLI in the usual install locations plus PATH.
func temperPath() -> String? {
    if let explicit = ProcessInfo.processInfo.environment["TEMPER_BIN"],
       FileManager.default.isExecutableFile(atPath: explicit) {
        return explicit
    }
    // Resources, not MacOS: the app executable is Temper, and the volume is
    // case-insensitive, so MacOS/temper overwrites the app binary.
    let bundled = Bundle.main.bundleURL
        .appendingPathComponent("Contents/Resources/temper", isDirectory: false).path
    if FileManager.default.isExecutableFile(atPath: bundled) {
        return bundled
    }
    let home = NSHomeDirectory() as NSString
    let candidates = [
        home.appendingPathComponent("p/temper/dist/temper"),
        "/opt/homebrew/bin/temper",
        "/usr/local/bin/temper",
        "/usr/bin/temper",
        home.appendingPathComponent("go/bin/temper"),
        home.appendingPathComponent(".local/bin/temper"),
    ]
    for path in candidates where FileManager.default.isExecutableFile(atPath: path) {
        return path
    }
    if let pathEnv = ProcessInfo.processInfo.environment["PATH"] {
        for dir in pathEnv.split(separator: ":") {
            let candidate = "\(dir)/temper"
            if FileManager.default.isExecutableFile(atPath: candidate) {
                return candidate
            }
        }
    }
    return nil
}
