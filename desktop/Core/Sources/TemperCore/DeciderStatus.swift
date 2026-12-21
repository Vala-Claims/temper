import Foundation

/// DeciderStatus is the status surface for the advisory decision model,
/// decoded from `temper vcto decider status` JSON output. The Go side emits
/// honest health: enabled reflects the config switch, reachable reflects the
/// server's /health probe, and `reason` explains any non-running state. No
/// field is assumed — a partially decoded document from an older CLI reads
/// as `.unknown` rather than a fabricated state.
public struct DeciderStatus: Decodable, Equatable, Sendable {
    public enum State: String, Sendable {
        case running
        case disabled
        case unreachable
        case unknown
    }

    public let enabled: Bool?
    public let reachable: Bool?
    public let status: String?
    public let model: String?
    public let checkpoint: String?
    public let checkpointMatches: Bool?
    public let baseModel: String?
    public let device: String?
    public let calibration: Double?
    public let reason: String?

    public var state: State {
        guard let enabled else { return .unknown }
        if !enabled { return .disabled }
        switch reachable {
        case .some(true): return .running
        case .some(false): return .unreachable
        case nil: return .unknown
        }
    }

    /// The display line under the state dot: device and served checkpoint
    /// when reachable, the reason otherwise, never a placeholder.
    public var detail: String? {
        if state == .running {
            var parts: [String] = []
            if let device, !device.isEmpty { parts.append(device) }
            if let checkpoint, !checkpoint.isEmpty { parts.append(checkpoint) }
            if !parts.isEmpty { return parts.joined(separator: " · ") }
            return nil
        }
        if let reason, !reason.isEmpty { return reason }
        return nil
    }

    public init(enabled: Bool?, reachable: Bool?, status: String? = nil, model: String? = nil,
                checkpoint: String? = nil, checkpointMatches: Bool? = nil, baseModel: String? = nil,
                device: String? = nil, calibration: Double? = nil, reason: String? = nil) {
        self.enabled = enabled
        self.reachable = reachable
        self.status = status
        self.model = model
        self.checkpoint = checkpoint
        self.checkpointMatches = checkpointMatches
        self.baseModel = baseModel
        self.device = device
        self.calibration = calibration
        self.reason = reason
    }

    private enum CodingKeys: String, CodingKey {
        case enabled, reachable, status, model, checkpoint
        case checkpointMatches = "checkpoint_matches"
        case baseModel = "base_model"
        case device, calibration, reason
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled)
        self.reachable = try c.decodeIfPresent(Bool.self, forKey: .reachable)
        self.status = try c.decodeIfPresent(String.self, forKey: .status)
        self.model = try c.decodeIfPresent(String.self, forKey: .model)
        self.checkpoint = try c.decodeIfPresent(String.self, forKey: .checkpoint)
        self.checkpointMatches = try c.decodeIfPresent(Bool.self, forKey: .checkpointMatches)
        self.baseModel = try c.decodeIfPresent(String.self, forKey: .baseModel)
        self.device = try c.decodeIfPresent(String.self, forKey: .device)
        self.calibration = try c.decodeIfPresent(Double.self, forKey: .calibration)
        self.reason = try c.decodeIfPresent(String.self, forKey: .reason)
    }
}
