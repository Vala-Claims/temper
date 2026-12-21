import Foundation
import Testing
@testable import TemperCore

@Test func vctoPathsPointUnderUserConfig() {
    let snap = VCTOPaths.dashboardSnapshotURL
    let ledger = VCTOPaths.ledgerURL
    #expect(snap.lastPathComponent == VCTOPaths.snapshotFileName)
    #expect(ledger.lastPathComponent == VCTOPaths.ledgerFileName)
    #expect(snap.deletingLastPathComponent() == ledger.deletingLastPathComponent())
    #expect(snap.path.contains("temper"))
    #expect(snap.path.contains(VCTOPaths.directoryName))
    let cfg = VCTOPaths.temperConfigURL
    #expect(cfg.lastPathComponent == VCTOPaths.temperConfigFileName)
    #expect(cfg.deletingLastPathComponent() == VCTOPaths.temperConfigRootURL)
}