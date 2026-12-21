import Foundation

/// ConnectorStatus is the status surface for one installed connector,
/// decoded from `temper vcto connectors <name> status` JSON output.
/// The `credential` field carries the CLI's redacted summary (team, bot,
/// masked token) — it never contains the raw token, so displaying it is safe.
public struct ConnectorStatus: Decodable, Equatable, Sendable {
    public enum State: String, Decodable, Sendable {
        case connected
        case disconnected
        case unknown
    }

    public let name: String
    public let connected: Bool
    public let credential: String?
    public let reason: String?

    public var state: State {
        if connected { return .connected }
        if reason != nil && !connected { return .disconnected }
        return credential == nil && reason == nil ? .unknown : .disconnected
    }

    public init(name: String = "", connected: Bool, credential: String?, reason: String?) {
        self.name = name
        self.connected = connected
        self.credential = credential
        self.reason = reason
    }

    private enum CodingKeys: String, CodingKey {
        case name, connected, credential, reason
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        // `name` is present only in rollup documents; the per-connector CLI
        // status output omits it, so it defaults rather than failing decode.
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.connected = try c.decode(Bool.self, forKey: .connected)
        self.credential = try c.decodeIfPresent(String.self, forKey: .credential)
        self.reason = try c.decodeIfPresent(String.self, forKey: .reason)
    }

    /// decodeStatus parses one CLI status document. Unknown JSON keys are
    /// tolerated so older CLIs still decode.
    public static func decode(_ data: Data) throws -> ConnectorStatus {
        try JSONDecoder().decode(ConnectorStatus.self, from: data)
    }

    /// decodeList parses `temper vcto connectors list` JSON output.
    public static func decodeList(_ data: Data) throws -> [ConnectorStatus] {
        try JSONDecoder().decode([ConnectorStatus].self, from: data)
    }
}

/// ConnectorStatuses wraps the dashboard's connector rollup.
public struct ConnectorReport: Decodable, Equatable, Sendable {
    public let generatedAt: Date?
    public let connectors: [ConnectorStatus]

    public init(generatedAt: Date? = nil, connectors: [ConnectorStatus]) {
        self.generatedAt = generatedAt
        self.connectors = connectors
    }

    public static func decode(_ data: Data) throws -> ConnectorReport {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .iso8601
        return try decoder.decode(ConnectorReport.self, from: data)
    }

    public func connector(named name: String) -> ConnectorStatus? {
        connectors.first { $0.name == name }
    }
}
