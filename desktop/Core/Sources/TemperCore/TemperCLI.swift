import Foundation

/// One invocation context for the dashboard's short-lived CLI commands.
public struct TemperCLI: Sendable {
    public struct Result: Sendable {
        public let stdout: Data?
        public let stderr: String
        public let exitCode: Int32?
        public var ok: Bool { exitCode == 0 }
    }

    private let path: String
    private let profile: String?
    private let ledger: String?

    public init(path: String, profile: String? = nil, ledger: String? = nil) {
        self.path = path
        self.profile = profile
        self.ledger = ledger
    }

    /// Callers supply action-specific arguments only. Flags belong to leaf
    /// commands: e.g. review remind takes --db but review merge does not.
    public func arguments(_ args: [String]) -> [String] {
        guard args.count >= 2, args[0] == "vcto" else { return args }
        var command = args
        let action = args.count > 2 ? args[2] : ""
        let close = args[1] == "acceptance" && action == "close"
        if let profile {
            if ["sync", "conductor", "triage", "assign", "handoff", "linear"].contains(args[1]) || close {
                command += ["--profile", profile]
            } else if args[1] == "connectors" && action == "list" {
                command += ["--linear-profile", profile]
            }
        }
        let usesLedger = ["sync", "conductor", "triage", "assign", "handoff", "issues", "ask",
                          "schedule", "pause", "dispatch"].contains(args[1])
            || close || (args[1] == "review" && ["remind", "override"].contains(action))
        if let ledger, usesLedger { command += ["--db", ledger] }
        return command
    }

    /// Capture both streams even on nonzero exits. The caller decides whether
    /// a particular command's output is safe to persist (never log OAuth).
    public func run(_ args: [String], cwd: String? = nil, environment: [String: String] = [:],
                    timeout: TimeInterval? = nil) async -> Result {
        await withCheckedContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                let process = Process()
                process.executableURL = URL(fileURLWithPath: path)
                process.arguments = arguments(args)
                if let cwd { process.currentDirectoryURL = URL(fileURLWithPath: cwd) }
                if !environment.isEmpty {
                    process.environment = ProcessInfo.processInfo.environment.merging(environment) { _, new in new }
                }
                let out = Pipe(), err = Pipe()
                process.standardOutput = out
                process.standardError = err
                do {
                    try process.run()
                } catch {
                    continuation.resume(returning: Result(stdout: nil, stderr: error.localizedDescription, exitCode: nil))
                    return
                }

                // Either pipe can fill first. Wait off the cooperative pool,
                // including for EOF if a subprocess inherits an output handle.
                let group = DispatchGroup()
                let stdout = StreamCapture(), stderr = StreamCapture()
                stdout.drain(out, in: group)
                stderr.drain(err, in: group)
                DispatchQueue.global().async(group: group) { process.waitUntilExit() }
                if let timeout, group.wait(timeout: .now() + timeout) == .timedOut {
                    if process.isRunning { process.terminate() }
                    continuation.resume(returning: Result(stdout: nil, stderr: "Command timed out after \(timeout)s.", exitCode: nil))
                    return
                }
                group.wait()
                continuation.resume(returning: Result(stdout: stdout.data,
                                                    stderr: String(decoding: stderr.data, as: UTF8.self),
                                                    exitCode: process.terminationStatus))
            }
        }
    }
}

/// One writer per instance. Read only after its dispatch group has completed.
private final class StreamCapture: @unchecked Sendable {
    private(set) var data = Data()

    func drain(_ pipe: Pipe, in group: DispatchGroup) {
        DispatchQueue.global().async(group: group) { [self] in
            data = pipe.fileHandleForReading.readDataToEndOfFile()
        }
    }
}
