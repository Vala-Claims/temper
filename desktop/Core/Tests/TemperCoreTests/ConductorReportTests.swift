import Foundation
import Testing

@testable import TemperCore

struct ConductorReportTests {
    @Test func decodesGoContractAndRejectsUnknownVersions() throws {
        var root = URL(fileURLWithPath: #filePath)
        for _ in 0..<5 { root.deleteLastPathComponent() }
        let data = try Data(contentsOf: root.appendingPathComponent("internal/vcto/testdata/conductor-v1.json"))
        let report = try #require(ConductorReport.decode(data))
        #expect(report.repo == "o/r")
        #expect(report.openPRs == "0")
        #expect(report.triage == "2")
        var document = try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
        document["triage_enabled"] = false
        document["triage_found"] = 0
        document["triage_applied"] = 0
        let disabled = try JSONSerialization.data(withJSONObject: document)
        #expect(ConductorReport.decode(disabled)?.triage == "-")
        document["triage_enabled"] = true
        let empty = try JSONSerialization.data(withJSONObject: document)
        #expect(ConductorReport.decode(empty)?.triage == "0")
        document["schema_version"] = 2
        let future = try JSONSerialization.data(withJSONObject: document)
        #expect(ConductorReport.decode(future) == nil)
        #expect(ConductorReport.decode(Data("{}".utf8)) == nil)
    }

    @Test func parsesSummaryLine() {
        let stdout = """
        conductor 2026-12-05T07:00:00Z repo=Sample/app prs=3 review=1 progress=2 workers=2
        """
        let report = ConductorReport.parse(Data(stdout.utf8))
        #expect(report?.repo == "Sample/app")
        #expect(report?.openPRs == "3")
        #expect(report?.inReview == "1")
        #expect(report?.inProgress == "2")
        #expect(report?.activeWorkers == "2")
        #expect(report?.observedAt == "2026-12-05T07:00:00Z")
    }

    @Test func ignoresNonSummaryLines() {
        let stdout = """
        some other output
        still not a summary
        """
        #expect(ConductorReport.parse(Data(stdout.utf8)) == nil)
    }

    @Test func toleratesMissingFields() {
        let stdout = "conductor 2026-12-05T07:00:00Z repo=a/b prs=4"
        let report = ConductorReport.parse(Data(stdout.utf8))
        #expect(report?.openPRs == "4")
        #expect(report?.inReview == "-")
        #expect(report?.activeWorkers == "-")
        #expect(report?.triage == "-")
    }

    @Test func parsesTriageField() {
        let stdout = "conductor 2026-12-05T07:00:00Z repo=a/b prs=4 review=0 progress=0 workers=1 triage=2"
        let report = ConductorReport.parse(Data(stdout.utf8))
        #expect(report?.triage == "2")
        #expect(report?.repo == "a/b")
    }
}
