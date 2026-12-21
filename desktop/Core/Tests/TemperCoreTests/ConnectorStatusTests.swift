import Testing
import Foundation
@testable import TemperCore

@Suite struct ConnectorStatusTests {
    @Test func decodesConnectedStatus() throws {
        let json = #"{"connected":true,"credential":"team=Vala bot=Temper VCTO token=xoxb-fi…"}"#.data(using: .utf8)!
        let status = try ConnectorStatus.decode(json)
        #expect(status.connected)
        #expect(status.state == .connected)
        #expect(status.credential?.contains("team=Vala") == true)
        // The redacted summary must never carry a full token.
        #expect(!status.credential!.contains("ixture-secret-tok"))
    }

    @Test func decodesDisconnectedWithReason() throws {
        let json = #"{"connected":false,"reason":"keychain store requires macOS"}"#.data(using: .utf8)!
        let status = try ConnectorStatus.decode(json)
        #expect(!status.connected)
        #expect(status.state == .disconnected)
        #expect(status.reason?.contains("macOS") == true)
    }

    @Test func decodesDisconnectedWithoutReason() throws {
        let json = #"{"connected":false,"credential":""}"#.data(using: .utf8)!
        let status = try ConnectorStatus.decode(json)
        #expect(!status.connected)
        #expect(status.state == .disconnected)
    }

    @Test func reportRoundTripsConnectors() throws {
        let json = """
        {"generated_at":"2026-11-21T05:00:00Z","connectors":[
          {"name":"slack","connected":true,"credential":"team=Vala bot=Temper token=xoxb-fi…"},
          {"name":"linear","connected":false,"reason":"not installed"}
        ]}
        """.data(using: .utf8)!
        let report = try ConnectorReport.decode(json)
        #expect(report.connectors.count == 2)
        #expect(report.connector(named: "slack")?.connected == true)
        #expect(report.connector(named: "linear")?.connected == false)
        #expect(report.connector(named: "github") == nil)
    }

    @Test func reportEmptyIsAllowed() throws {
        let json = #"{"connectors":[]}"#.data(using: .utf8)!
        let report = try ConnectorReport.decode(json)
        #expect(report.connectors.isEmpty)
        #expect(report.connector(named: "slack") == nil)
    }

    @Test func malformedStatusFails() {
        // A reader that can't parse its input must error, never fabricate.
        #expect(throws: (any Error).self) {
            try ConnectorStatus.decode(Data("not json".utf8))
        }
        #expect(throws: (any Error).self) {
            // Missing required field.
            try ConnectorStatus.decode(Data("{}".utf8))
        }
    }
}
