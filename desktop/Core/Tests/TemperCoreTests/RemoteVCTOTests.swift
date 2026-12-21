import Foundation
import Testing
@testable import TemperCore

struct RemoteVCTOConfigTests {
    @Test func acceptsTailscaleHost() {
        #expect(RemoteVCTOConfig.normalizedValidated("http://runner.tailnet:8089") == "http://runner.tailnet:8089")
        #expect(RemoteVCTOConfig.normalizedValidated("http://runner.tail-scale.ts.net:8089") != nil)
        #expect(RemoteVCTOConfig.normalizedValidated("http://runner.tailnet:8089/") == "http://runner.tailnet:8089")
    }
    @Test func deniesLoopback() {
        #expect(RemoteVCTOConfig.normalizedValidated("http://127.0.0.1:8089") == nil)
        #expect(RemoteVCTOConfig.normalizedValidated("http://127.5.6.7:8089") == nil)
        #expect(RemoteVCTOConfig.normalizedValidated("http://localhost:8089") == nil)
        #expect(RemoteVCTOConfig.normalizedValidated("http://[::1]:8089") == nil)
    }
    @Test func deniesNonHttpAndIP() {
        #expect(RemoteVCTOConfig.normalizedValidated("https://runner.tailnet:8089") == nil)
        #expect(RemoteVCTOConfig.normalizedValidated("http://100.64.0.1:8089") == nil)
        #expect(RemoteVCTOConfig.normalizedValidated("http://runner") == nil)
        #expect(RemoteVCTOConfig.normalizedValidated("") == nil)
    }
    @Test func trimsWhitespace() {
        #expect(RemoteVCTOConfig.normalizedValidated("  http://runner.tailnet:8089  ") == "http://runner.tailnet:8089")
    }
}

struct RemoteHealthzTests {
    @Test func decodesHealthz() throws {
        let json = #"{"ok":true,"ledger":true,"snapshot_present":true,"conductor_last_run":"2026-12-15T00:00:00Z"}"#
        let h = try RemoteHealthz.decode(Data(json.utf8))
        #expect(h.ok == true)
        #expect(h.ledger == true)
        #expect(h.snapshotPresent == true)
    }
}

struct RemoteSnapshotStoreTests {
    @Test func makeRequestHasHeaders() {
        let base = URL(string: "http://runner.tailnet:8089")!
        let store = RemoteSnapshotStore(baseURL: base)
        let req = store.makeRequest(path: "/v1/snapshot")!
        #expect(req.value(forHTTPHeaderField: "X-Temper-Remote") == "1")
        #expect(req.url?.path == "/v1/snapshot")
        #expect(req.value(forHTTPHeaderField: "If-None-Match") == nil)
        let req2 = store.makeRequest(path: "/v1/snapshot", etag: "\"abc\"")!
        #expect(req2.value(forHTTPHeaderField: "If-None-Match") == "\"abc\"")
    }

    @Test func temperCLIRemoteRequestHasHeaders() {
        let url = URL(string: "http://runner.tailnet:8089/v1/snapshot")!
        let req = TemperCLI.remoteRequest(url: url, etag: "W/\"1\"", timeout: 5)
        #expect(req.value(forHTTPHeaderField: "X-Temper-Remote") == "1")
        #expect(req.value(forHTTPHeaderField: "If-None-Match") == "W/\"1\"")
        #expect(req.timeoutInterval == 5)
    }
}
