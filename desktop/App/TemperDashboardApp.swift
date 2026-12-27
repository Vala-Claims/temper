import Sparkle
import SwiftUI

/// Shared tab selection so the View menu and the segmented picker drive
/// the same state.
@MainActor
@Observable final class DashboardModel {
    var tab: DashboardTab = .cycle
}

@main
struct TemperDashboardApp: App {
    @State private var model = DashboardModel()
    // Retains the updater for the app's lifetime; checks on launch.
    private let updaterController = SPUStandardUpdaterController(
        startingUpdater: true, updaterDelegate: nil, userDriverDelegate: nil)

    var body: some Scene {
        WindowGroup("Temper") {
            FactoryDashboard()
                .environment(model)
        }
        .defaultSize(width: 1020, height: 710)
        .windowToolbarStyle(.unified)
        .commands {
            CommandGroup(after: .appInfo) {
                Button("Check for Updates…") {
                    updaterController.checkForUpdates(nil)
                }
                .disabled(!updaterController.updater.canCheckForUpdates)
            }
            CommandMenu("View") {
                ForEach(Array(DashboardTab.allCases.enumerated()), id: \.element.id) { index, choice in
                    Button(choice.rawValue) { model.tab = choice }
                        .keyboardShortcut(KeyEquivalent(Character("\(index + 1)")), modifiers: .command)
                }
            }
        }
        Settings {
            DashboardSettingsView()
        }
    }
}
