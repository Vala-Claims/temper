import Foundation
import Testing

@testable import TemperCore

struct TemperCLITests {
    private let cli = TemperCLI(path: "/bin/sh", profile: "work", ledger: "/dir with spaces/db")

    @Test func routesOnlySupportedFlags() {
        for command in [["sync"], ["handoff", "VAL-9"], ["conductor", "--once"], ["assign", "VAL-9"],
                        ["triage", "VAL-9"], ["acceptance", "close", "VAL-9"]] {
            let args = cli.arguments(["vcto"] + command)
            #expect(args.suffix(4) == ["--profile", "work", "--db", "/dir with spaces/db"])
        }
        #expect(cli.arguments(["vcto", "connectors", "list"]).suffix(2) == ["--linear-profile", "work"])
        #expect(cli.arguments(["vcto", "linear", "directory"]).suffix(2) == ["--profile", "work"])
        #expect(cli.arguments(["vcto", "review", "merge"]) == ["vcto", "review", "merge"])
        #expect(cli.arguments(["vcto", "dispatch", "claims"]) == ["vcto", "dispatch", "claims", "--db", "/dir with spaces/db"])
        #expect(cli.arguments(["vcto", "acceptance", "--bundle", "file"]) == ["vcto", "acceptance", "--bundle", "file"])
        #expect(cli.arguments(["pr", "ready"]) == ["pr", "ready"])
    }

    @Test func drainsBothPipesAndPreservesExitStatus() async {
        let result = await cli.run(["-c", "head -c 200000 /dev/zero >&2; head -c 200000 /dev/zero; exit 7"], timeout: 5)
        #expect(result.exitCode == 7)
        #expect(!result.ok)
        #expect(result.stdout?.count == 200000)
        #expect(result.stderr.utf8.count == 200000)
    }

    @Test func usesCheckoutAndEnvironment() async {
        let result = await cli.run(["-c", "printf '%s:%s' \"$PWD\" \"$TEST_VALUE\""], cwd: "/", environment: ["TEST_VALUE": "two words"])
        #expect(result.ok)
        #expect(result.stdout == Data("/:two words".utf8))
    }

    @Test func reportsLaunchFailureAndTimeout() async {
        let missing = await TemperCLI(path: "/no/such/temper").run([])
        #expect(!missing.ok && missing.exitCode == nil && !missing.stderr.isEmpty)
        let slow = await cli.run(["-c", "exec sleep 10"], timeout: 0.1)
        #expect(!slow.ok && slow.stderr.contains("timed out"))
    }
}
