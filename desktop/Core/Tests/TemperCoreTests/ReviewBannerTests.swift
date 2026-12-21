import Foundation
import Testing
@testable import TemperCore

struct ReviewBannerTests {
    @Test func bannerWithQuota() throws {
        let json = """
        {"schema_version":1,"observed_at":"2026-12-16T12:30:00Z","repo":"o/r","open_prs":0,"in_review":0,"in_progress":0,"active_workers":0,"held_claims":0,"triage_enabled":false,"triage_found":0,"triage_applied":0,"applied":false,"review_enabled":true,"review_provider":"ollama-cloud","review_quota":84}
        """
        let report = try #require(ConductorReport.decode(Data(json.utf8)))
        #expect(report.reviewEnabled == true)
        #expect(report.reviewProvider == "ollama-cloud")
        #expect(report.reviewQuota == "84")
        #expect(report.reviewBanner == "review via ollama-cloud (84%) → spark (fallback)")
    }

    @Test func sparkFallbackBanner() throws {
        let json = """
        {"schema_version":1,"observed_at":"2026-12-16T12:30:00Z","repo":"o/r","open_prs":0,"in_review":0,"in_progress":0,"active_workers":0,"held_claims":0,"triage_enabled":false,"triage_found":0,"triage_applied":0,"applied":false,"review_enabled":true,"review_provider":"spark"}
        """
        let report = try #require(ConductorReport.decode(Data(json.utf8)))
        #expect(report.reviewBanner == "review via spark (fallback)")
    }

    @Test func legacyWithoutReviewHasNoBanner() throws {
        var root = URL(fileURLWithPath: #filePath)
        for _ in 0..<5 { root.deleteLastPathComponent() }
        let data = try Data(contentsOf: root.appendingPathComponent("internal/vcto/testdata/conductor-v1.json"))
        let report = try #require(ConductorReport.decode(data))
        #expect(report.reviewEnabled == false)
        #expect(report.reviewBanner == nil)
    }

    @Test func parsesReviewProviderFromText() {
        let stdout = "conductor 2026-12-16T12:30:00Z repo=a/b prs=2 review=1 progress=0 workers=1 triage=0 review_provider=ollama-cloud review_quota=84"
        let report = ConductorReport.parse(Data(stdout.utf8))
        #expect(report?.reviewProvider == "ollama-cloud")
        #expect(report?.reviewQuota == "84")
        #expect(report?.reviewBanner == "review via ollama-cloud (84%) → spark (fallback)")
    }

    @Test func fallbackBannerFromText() {
        let stdout = "conductor 2026-12-16T12:30:00Z repo=a/b prs=0 review=0 progress=0 workers=0 review_provider=spark"
        let report = ConductorReport.parse(Data(stdout.utf8))
        #expect(report?.reviewBanner == "review via spark (fallback)")
    }
}
