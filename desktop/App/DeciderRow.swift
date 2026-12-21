import AppKit
import SwiftUI
import TemperCore

/// DeciderRow is the local decision-model row in the Connectors sheet.
/// Turning the switch on persists the config and, when nothing is listening,
/// starts `strands-decider serve`. Turning it off stops only the process
/// this app started.
struct DeciderRow: View {
    @ObservedObject private var controller = DeciderController.shared
    @State private var status: DeciderStatus?
    @State private var busy = false
    @State private var note: String?
    @State private var url = "http://127.0.0.1:8377"
    @State private var checkpoint = "StrandsAgents/strands-decider-2B-qwen3.5-v1-2610"

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: "cpu")
                .font(.title3)
                .frame(width: 32)
                .foregroundStyle(.secondary)
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 8) {
                    Text("Strands Decider").font(.body.bold())
                    Text(statusLabel).font(.caption).foregroundStyle(statusColor)
                    if controller.phase == .installing || controller.phase == .downloading || controller.phase == .starting {
                        ProgressView().controlSize(.small)
                    }
                }
                Text("Local advisory decision model. It never gates or acts, only suggests.").font(.caption).foregroundStyle(.secondary)
                if let detail = controller.detail, !detail.isEmpty {
                    Text(verbatim: detail).font(.caption).foregroundStyle(statusColor).lineLimit(3)
                } else if let detail = status?.detail, !detail.isEmpty, controller.phase == .idle {
                    Text(verbatim: detail).font(.caption.monospaced()).foregroundStyle(statusColor).lineLimit(2)
                }
                if let note, !note.isEmpty {
                    Text(verbatim: note).font(.caption).foregroundStyle(.red).lineLimit(3)
                }
                TextField("serve URL", text: $url)
                    .textFieldStyle(.roundedBorder).font(.caption.monospaced()).frame(maxWidth: 260)
                TextField("checkpoint", text: $checkpoint)
                    .textFieldStyle(.roundedBorder).font(.caption.monospaced()).frame(maxWidth: 340)
            }
            Spacer()
            Toggle("Enabled", isOn: Binding(
                get: { controller.phase != .idle || status?.state == .running || status?.state == .unreachable },
                set: { on in toggleDecider(on) }
            ))
            .toggleStyle(.switch)
            .disabled(busy)
        }
        .padding(12)
        .background(.quaternary, in: RoundedRectangle(cornerRadius: 9))
        .accessibilityElement(children: .combine)
        .task { deciderRefresh() }
    }

    private var statusLabel: String {
        switch controller.phase {
        case .installing: return "installing"
        case .downloading: return "downloading model"
        case .starting: return "starting"
        case .failed: return "failed"
        case .idle:
            switch status?.state {
            case .running: return "running"
            case .disabled: return "disabled"
            case .unreachable: return "unreachable"
            case .unknown, nil: return "unknown"
            }
        }
    }

    private var statusColor: Color {
        switch controller.phase {
        case .downloading, .starting, .installing: return .orange
        case .failed: return .red
        case .idle:
            switch status?.state {
            case .running: return .green
            case .unreachable: return .orange
            default: return .secondary
            }
        }
    }

    private var deciderCLIArgs: [String] {
        ["--config", VCTOPaths.temperConfigPath]
    }

    private func deciderRefresh() {
        guard let path = temperPath() else {
            note = "The temper CLI was not found."
            status = nil
            return
        }
        _ = VCTOPaths.ensureTemperConfigFile()
        Task {
            if let decoded = await DeciderController.readStatus(temper: path, configArgs: deciderCLIArgs) {
                status = decoded
                if decoded.state == .running {
                    controller.markRunning()
                } else if decoded.state == .unreachable, controller.phase == .idle {
                    controller.start(temper: path, configArgs: deciderCLIArgs, checkpoint: checkpoint, serveURL: url)
                }
            } else if controller.phase == .idle {
                status = DeciderStatus(enabled: nil, reachable: nil, reason: "decider status unreadable")
            }
        }
    }

    private func toggleDecider(_ on: Bool) {
        guard let path = temperPath() else { return }
        guard VCTOPaths.ensureTemperConfigFile() else {
            note = "Could not create \(VCTOPaths.temperConfigPath)."
            return
        }
        busy = true
        note = nil
        if !on {
            controller.stop()
        }
        var args = deciderCLIArgs + ["vcto", "decider", "configure", on ? "--enable" : "--disable"]
        if on {
            args += ["--url", url, "--checkpoint", checkpoint]
        }
        Task {
            defer { busy = false }
            let result = await DeciderController.run(path, args: args)
            if !result.ok {
                note = "The decider switch write did not verify: " + (result.stderr.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? "no answer." : result.stderr)
                deciderRefresh()
                return
            }
            if on {
                controller.start(
                    temper: path,
                    configArgs: deciderCLIArgs,
                    checkpoint: checkpoint.trimmingCharacters(in: .whitespaces),
                    serveURL: url.trimmingCharacters(in: .whitespaces)
                )
            }
            deciderRefresh()
        }
    }
}

@MainActor
final class DeciderController: ObservableObject {
    static let shared = DeciderController()

    enum Phase: Equatable {
        case idle
        case installing
        case downloading
        case starting
        case failed
    }

    @Published private(set) var phase: Phase = .idle
    @Published private(set) var detail: String?
    private var process: Process?
    private var poll: Task<Void, Never>?
    private var owned = false

    private init() {
        NotificationCenter.default.addObserver(forName: NSApplication.willTerminateNotification, object: nil, queue: .main) { _ in
            Task { @MainActor in DeciderController.shared.stop() }
        }
    }

    func markRunning() {
        guard phase == .downloading || phase == .starting else { return }
        phase = .idle
        detail = nil
        poll?.cancel()
    }

    func stop() {
        poll?.cancel()
        poll = nil
        if owned, let process, process.isRunning {
            process.terminate()
        }
        process = nil
        owned = false
        Self.clearPid()
        phase = .idle
        detail = nil
    }

    func start(temper: String, configArgs: [String], checkpoint: String, serveURL: String) {
        poll?.cancel()
        if process?.isRunning == true { return }
        if let pid = Self.readPid(), Darwin.kill(pid, 0) == 0 {
            // A previously launched serve process still owns the port;
            // just wait for its /health to answer.
            owned = false
            pollExternal(temper: temper, configArgs: configArgs, pid: pid)
            return
        }
        phase = .starting
        detail = "Checking the decider…"
        Task {
            if let status = await Self.readStatus(temper: temper, configArgs: configArgs), status.state == .running {
                phase = .idle
                detail = nil
                return
            }
            let ready = DeciderLaunch.weightsReady(
                hub: DeciderLaunch.hubDirectory(home: FileManager.default.homeDirectoryForCurrentUser, environment: ProcessInfo.processInfo.environment),
                repoID: checkpoint
            )
            phase = ready ? .starting : .downloading
            detail = ready
                ? "Loading \(checkpoint)…"
                : "Downloading \(checkpoint) into the Hugging Face cache."
            do {
                let binary = try await resolveBinary()
                let launched = Process()
                launched.executableURL = URL(fileURLWithPath: binary)
                launched.arguments = DeciderLaunch.serveArguments(checkpoint: checkpoint, serveURL: serveURL)
                var env = ProcessInfo.processInfo.environment
                env["PATH"] = Self.toolPath
                launched.environment = env
                let pipe = Pipe()
                launched.standardOutput = pipe
                launched.standardError = pipe
                try launched.run()
                process = launched
                owned = true
                Self.writePid(launched.processIdentifier)
                watch(pipe)
                pollHealth(temper: temper, configArgs: configArgs, process: launched)
            } catch {
                phase = .failed
                detail = error.localizedDescription
            }
        }
    }

    /// pollExternal watches a serve process this instance did not spawn:
    /// it flips to idle once /health answers, or fails when the pid dies
    /// without ever answering.
    private func pollExternal(temper: String, configArgs: [String], pid: Int32) {
        phase = .starting
        detail = "Waiting for the decider on \(pid)…"
        poll = Task {
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(2))
                if Task.isCancelled { return }
                if let status = await Self.readStatus(temper: temper, configArgs: configArgs), status.state == .running {
                    phase = .idle
                    detail = nil
                    return
                }
                if Darwin.kill(pid, 0) != 0 {
                    phase = .failed
                    detail = "strands-decider exited before /health answered."
                    return
                }
            }
        }
    }

    private func watch(_ pipe: Pipe) {
        pipe.fileHandleForReading.readabilityHandler = { handle in
            let data = handle.availableData
            guard !data.isEmpty, let text = String(data: data, encoding: .utf8) else { return }
            let line = text.split(whereSeparator: \.isNewline).map(String.init).last { !$0.isEmpty }
            Task { @MainActor in
                guard let line else { return }
                if line.localizedCaseInsensitiveContains("download") || line.localizedCaseInsensitiveContains("fetching") {
                    self.phase = .downloading
                }
                if self.phase == .downloading || self.phase == .starting || self.phase == .installing {
                    self.detail = String(line.prefix(180))
                }
            }
        }
    }

    private func pollHealth(temper: String, configArgs: [String], process: Process) {
        poll = Task {
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(2))
                if Task.isCancelled { return }
                if !process.isRunning {
                    phase = .failed
                    detail = "strands-decider exited before /health answered."
                    owned = false
                    self.process = nil
                    return
                }
                if let status = await Self.readStatus(temper: temper, configArgs: configArgs), status.state == .running {
                    phase = .idle
                    detail = nil
                    return
                }
            }
        }
    }

    private func resolveBinary() async throws -> String {
        if let found = Self.strandsDeciderPath() { return found }
        phase = .installing
        detail = "Installing strands-decider…"
        if let pipx = Self.pipxPath() {
            let result = await Self.run(pipx, args: ["install", "strands-decider[mlx]"])
            if result.ok, let found = Self.strandsDeciderPath() { return found }
        }
        if let uv = Self.uvPath() {
            let result = await Self.run(uv, args: ["tool", "install", "strands-decider[mlx]"])
            if result.ok, let found = Self.strandsDeciderPath() { return found }
        }
        throw DeciderLaunchError("strands-decider is not installed; install it with pipx or uv (uv tool install strands-decider[mlx]).")
    }

    static func readStatus(temper: String, configArgs: [String]) async -> DeciderStatus? {
        let result = await run(temper, args: configArgs + ["vcto", "decider", "status"])
        guard result.ok, let data = result.stdout else { return nil }
        return try? JSONDecoder().decode(DeciderStatus.self, from: data)
    }

    static func run(_ path: String, args: [String]) async -> TemperCLI.Result {
        await TemperCLI(path: path).run(args, environment: ["PATH": toolPath])
    }

    private static var toolPath: String {
        let home = NSHomeDirectory()
        let extras = ["\(home)/.local/bin", "/opt/homebrew/bin", "/usr/local/bin"]
        let current = ProcessInfo.processInfo.environment["PATH"] ?? "/usr/bin:/bin:/usr/sbin:/sbin"
        var parts = current.split(separator: ":").map(String.init)
        for dir in extras.reversed() where !parts.contains(dir) {
            parts.insert(dir, at: 0)
        }
        return parts.joined(separator: ":")
    }

    private static func strandsDeciderPath() -> String? {
        executable(["strands-decider"])
    }

    private static func pipxPath() -> String? {
        executable(["pipx"])
    }

    private static func uvPath() -> String? {
        executable(["uv"])
    }

    private static let pidFile = URL(fileURLWithPath: NSTemporaryDirectory())
        .appendingPathComponent("temper-strands-decider.pid")

    private static func readPid() -> Int32? {
        guard let text = try? String(contentsOf: pidFile, encoding: .utf8) else { return nil }
        return Int32(text.trimmingCharacters(in: .whitespacesAndNewlines))
    }

    private static func writePid(_ pid: Int32) {
        try? String(pid).write(to: pidFile, atomically: true, encoding: .utf8)
    }

    private static func clearPid() {
        try? FileManager.default.removeItem(at: pidFile)
    }

    private static func executable(_ names: [String]) -> String? {
        for dir in toolPath.split(separator: ":") {
            for name in names {
                let path = "\(dir)/\(name)"
                if FileManager.default.isExecutableFile(atPath: path) { return path }
            }
        }
        return nil
    }
}

private struct DeciderLaunchError: LocalizedError {
    let message: String
    init(_ message: String) { self.message = message }
    var errorDescription: String? { message }
}
