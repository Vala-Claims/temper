import Foundation

/// DashboardLog formats one dashboard CLI invocation for `dashboard.log`.
/// The app appends the string; this type does not touch the filesystem.
public enum DashboardLog {
    /// One record. `exitCode` is nil when the dashboard returned before starting the process.
    /// stdout and stderr are trimmed and clipped. Nothing here is a credential.
    public static func record(at: Date, args: [String], exitCode: Int32?, stdout: String, stderr: String) -> String {
        let stamp = iso8601.string(from: at)
        let apply = args.contains("--apply") ? "true" : "false"
        let code = exitCode.map(String.init) ?? "-"
        var lines = [
            "\(stamp) exit=\(code) apply=\(apply)",
            "argv: \(args.joined(separator: " "))",
        ]
        let err = clip(stderr)
        let out = clip(stdout)
        if !err.isEmpty { lines.append("stderr: \(err)") }
        if !out.isEmpty { lines.append("stdout: \(out)") }
        return lines.joined(separator: "\n")
    }

    private static var iso8601: ISO8601DateFormatter {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime]
        formatter.timeZone = TimeZone(secondsFromGMT: 0)
        return formatter
    }

    private static func clip(_ text: String) -> String {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.count > 2_000 else { return trimmed }
        return String(trimmed.prefix(2_000)) + "…"
    }
}
