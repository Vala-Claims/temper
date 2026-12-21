import SwiftUI
import TemperCore

/// ConnectorsView lists the third-party connectors Temper can install and
/// shows their live status. OAuth flows are owned by the `temper` CLI.
struct ConnectorsView: View {
    @State private var connectors: [ConnectorStatus] = []
    @State private var busyName: String?
    @State private var message: String?
    @State private var cliPath: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Connectors")
                .font(.title2.bold())
                .accessibilityAddTraits(.isHeader)
            Text("Install third-party integrations. Credentials are stored in the macOS Keychain or the Linear MCP OAuth profile directory and never displayed in full.")
                .font(.callout)
                .foregroundStyle(.secondary)

            ForEach(connectors, id: \.name) { status in
                connectorRow(name: status.name, status: status)
            }

            if connectors.isEmpty {
                Text("No connectors reported by the CLI.")
                    .font(.callout).foregroundStyle(.secondary)
            }

            DeciderRow()

            if let message {
                Label(message, systemImage: "info.circle")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            }
            if connectors.isEmpty && cliPath == nil {
                Text("The `temper` CLI was not found. Install it (go install github.com/Vala-Claims/temper/cmd/temper@latest) to connect.")
                    .font(.callout)
                    .foregroundStyle(.orange)
            }
            Spacer()
        }
        .padding(24)
        .frame(minWidth: 480, minHeight: 360, alignment: .topLeading)
        .task { await refresh() }
    }

    private func connectorRow(name: String, status: ConnectorStatus?) -> some View {
        let key = name.lowercased()
        let rowBusy = busyName == key
        let icon: String
        let detail: String
        switch key {
        case "linear":
            icon = "checklist"
            detail = "Issue reads and writes via Linear MCP (vcto sync, triage, assign)"
        case "slack":
            icon = "bubble.left.and.bubble.right"
            detail = "Review requests and escalations for #pr-review-requests"
        default:
            icon = "puzzlepiece.extension"
            detail = "Connector reported by the temper CLI"
        }
        return HStack(alignment: .center, spacing: 12) {
            Image(systemName: icon)
                .font(.title3)
                .frame(width: 32)
                .foregroundStyle(.secondary)
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 8) {
                    Text(name).font(.body.bold())
                    statusBadge(status)
                }
                Text(detail).font(.caption).foregroundStyle(.secondary)
                if let cred = status?.credential, status?.connected == true {
                    Text(cred).font(.caption.monospaced()).foregroundStyle(.secondary)
                }
                if let reason = status?.reason, status?.connected == false {
                    Text(reason).font(.caption).foregroundStyle(.orange)
                }
            }
            Spacer()
            if key == "slack" {
                Button(rowBusy ? "Working…" : (status?.connected == true ? "Disconnect" : "Connect")) {
                    Task { await toggleSlack() }
                }
                .disabled(rowBusy)
            } else if key == "linear" {
                Button(rowBusy ? "Working…" : (status?.connected == true ? "Reconnect" : "Connect")) {
                    Task { await connectLinear() }
                }
                .disabled(rowBusy)
            }
        }
        .padding(12)
        .background(.quaternary, in: RoundedRectangle(cornerRadius: 9))
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder
    private func statusBadge(_ status: ConnectorStatus?) -> some View {
        if status?.state == .connected {
            Label("Connected", systemImage: "checkmark.circle.fill")
                .labelStyle(.titleAndIcon)
                .font(.caption)
                .foregroundStyle(.green)
        } else if status?.state == .disconnected {
            Label("Not connected", systemImage: "circle.dashed")
                .labelStyle(.titleAndIcon)
                .font(.caption)
                .foregroundStyle(.secondary)
        } else {
            Label("Checking…", systemImage: "ellipsis.circle")
                .labelStyle(.titleAndIcon)
                .font(.caption)
                .foregroundStyle(.secondary)
        }
    }

    @MainActor
    private func refresh() async {
        guard let path = temperPath() else { return }
        cliPath = path
        let profile = DashboardPreferences.linearProfile
        let result = await TemperCLI(path: path, profile: profile).run(["vcto", "connectors", "list"], timeout: 120)
        if result.ok, let data = result.stdout,
           let decoded = try? ConnectorStatus.decodeList(data) {
            connectors = decoded
            message = nil
        } else {
            connectors = []
            message = result.stderr.isEmpty ? "Could not read connector status." : result.stderr
        }
    }

    @MainActor
    private func toggleSlack() async {
        guard let path = cliPath ?? temperPath() else { return }
        let slack = connectors.first { $0.name == "slack" }
        busyName = "slack"
        defer { busyName = nil }
        let connect = slack?.connected != true
        let args = ["vcto", "connectors", "slack", connect ? "connect" : "disconnect"]
        let result = await TemperCLI(path: path).run(args, timeout: connect ? 180 : 30)
        await refresh()
        if !result.ok {
            let fallback = connect ? "Connect did not complete." : "Disconnect failed."
            message = result.stderr.isEmpty ? fallback : result.stderr
        } else {
            message = connect ? "Connected to Slack." : "Disconnected."
        }
    }

    @MainActor
    private func connectLinear() async {
        guard let path = cliPath ?? temperPath() else { return }
        busyName = "linear"
        defer { busyName = nil }
        let profile = DashboardPreferences.linearProfile
        let result = await TemperCLI(path: path, profile: profile).run(["vcto", "linear", "connect"], timeout: 300)
        await refresh()
        if !result.ok {
            message = result.stderr.isEmpty ? "Linear connect did not complete." : result.stderr
        } else {
            message = "Linear MCP authorized for profile \"\(profile)\"."
        }
    }
}