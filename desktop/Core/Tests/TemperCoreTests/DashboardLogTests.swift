import Foundation
import Testing
@testable import TemperCore

@Test func dashboardLogRecordsApplyExitAndStreams() {
    var calendar = Calendar(identifier: .gregorian)
    calendar.timeZone = TimeZone(secondsFromGMT: 0)!
    let at = calendar.date(from: DateComponents(year: 2026, month: 11, day: 23, hour: 7, minute: 15, second: 40))!
    let line = DashboardLog.record(
        at: at,
        args: ["vcto", "assign", "DEV-879", "--apply", "--worker", "cursor"],
        exitCode: 1,
        stdout: " {\"preview\":{}} \n",
        stderr: "revision mismatch\n"
    )
    #expect(line.contains("exit=1"))
    #expect(line.contains("apply=true"))
    #expect(line.contains("argv: vcto assign DEV-879 --apply --worker cursor"))
    #expect(line.contains("stderr: revision mismatch"))
    #expect(line.contains("stdout: {\"preview\":{}}"))
    #expect(line.hasPrefix("2026-11-23T07:15:40Z"))
}

@Test func dashboardLogMarksAClickThatNeverStarted() {
    let line = DashboardLog.record(
        at: Date(timeIntervalSince1970: 0),
        args: ["vcto", "assign", "VAL-1"],
        exitCode: nil,
        stdout: "",
        stderr: "Preview assign first so the launch can pin the issue revision."
    )
    #expect(line.contains("exit=-"))
    #expect(line.contains("apply=false"))
    #expect(!line.contains("stdout:"))
    #expect(line.contains("stderr: Preview assign first"))
}

@Test func dashboardLogPathSitsBesideTheLedger() {
    #expect(VCTOPaths.dashboardLogURL.lastPathComponent == VCTOPaths.dashboardLogFileName)
    #expect(VCTOPaths.dashboardLogURL.deletingLastPathComponent() == VCTOPaths.ledgerURL.deletingLastPathComponent())
}
