import Foundation

/// Validated remote VCTO base URL. Tailscale ACL is the perimeter — no in-app auth.
/// Only http:// + Tailscale MagicDNS hostname is accepted. Loopback is denied so
/// the remote view cannot be pointed at the local machine.
public enum RemoteVCTOConfig {
    public static let exampleURLString = "http://runner.tailnet:8089"
    public static let defaultsKey = "temper.dashboard.remoteVCTOBaseURL"

    /// Normalize and validate a user-supplied string. Empty → nil (cleared).
    /// Returns normalized URL string (no trailing slash) or nil if invalid.
    public static func normalizedValidated(_ raw: String) -> String? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty { return nil }
        guard let url = URL(string: trimmed),
              let scheme = url.scheme?.lowercased(), scheme == "http",
              let host = url.host, !host.isEmpty else { return nil }
        if isLoopback(host: host) { return nil }
        if isIPAddress(host) { return nil }
        // Require Tailscale MagicDNS hostname: must contain a dot, not pure IP.
        guard host.contains(".") else { return nil }
        // Normalize: strip trailing slash, keep port if present.
        var normalized = trimmed
        while normalized.hasSuffix("/") { normalized.removeLast() }
        return normalized
    }

    public static func validatedURL(_ raw: String) -> URL? {
        guard let s = normalizedValidated(raw) else { return nil }
        return URL(string: s)
    }

    private static func isLoopback(host: String) -> Bool {
        let h = host.lowercased()
        if h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "0.0.0.0" || h == "::" { return true }
        if h.hasPrefix("127.") { return true }
        return false
    }

    private static func isIPAddress(_ host: String) -> Bool {
        // IPv4
        let v4 = host.split(separator: ".")
        if v4.count == 4, v4.allSatisfy({ Int($0) != nil }) { return true }
        // IPv6 contains colon
        if host.contains(":") { return true }
        return false
    }
}
