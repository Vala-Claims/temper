package vcto

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPRReportContract(t *testing.T) {
	id := reviewIdentity{Version: 1, Repo: "demo/api", PR: 23, Head: strings.Repeat("b", 40), RunID: "fixture-run"}
	finding := reviewFinding{Path: "a.go", Line: 3, Severity: "high", Evidence: "nil dereference"}
	encode := func(result string, findings []reviewFinding) string {
		t.Helper()
		b, err := json.Marshal(reviewReport{id, result, findings})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	clean := encode("no_findings", []reviewFinding{})
	valid := encode("findings", []reviewFinding{finding})
	replace := func(old, new string) string { return strings.Replace(valid, old, new, 1) }
	for _, tc := range []struct{ name, body, want string }{
		{"clean", clean, "no_findings"}, {"actionable", valid, "findings"},
		{"empty", "", "invalid"}, {"truncated", valid[:len(valid)-1], "invalid"}, {"garbage", "bad", "invalid"},
		{"trailing", valid + clean, "invalid"}, {"unknown", `{"x":1,` + valid[1:], "invalid"},
		{"duplicate", `{"version":1,` + valid[1:], "invalid"}, {"duplicate nested", replace(`"line":3`, `"line":1,"line":3`), "invalid"},
		{"case", replace(`"head"`, `"Head"`), "invalid"}, {"version", replace(`"version":1`, `"version":2`), "invalid"},
		{"wrong repo", replace("demo/api", "demo/other"), "invalid"}, {"wrong pr", replace("23", "24"), "invalid"},
		{"stale", replace(id.Head, strings.Repeat("a", 40)), "invalid"}, {"wrong run", replace(id.RunID, "older"), "invalid"},
		{"severity", replace("high", "unknown"), "invalid"}, {"zero", replace(`"line":3`, `"line":0`), "invalid"},
		{"blank", replace(finding.Evidence, "  "), "invalid"}, {"long", replace(finding.Evidence, strings.Repeat("x", 4097)), "invalid"},
		{"bad utf8", replace(finding.Evidence, "\xff"), "invalid"}, {"null", encode("no_findings", nil), "invalid"},
		{"implicit", encode("findings", []reviewFinding{}), "invalid"}, {"conflict", encode("no_findings", []reviewFinding{finding}), "invalid"},
		{"partial", encode("findings", []reviewFinding{finding, {}}), "invalid"},
		{"too many", replace(`[{`, `[`+strings.Repeat(`{"severity":"high","line":3,"path":"a.go","evidence":"bug"},`, 100)+`{`), "invalid"},
		{"oversize", valid + strings.Repeat(" ", 2<<20), "invalid"},
		{"missing", "", "missing"}, {"symlink", valid, "invalid"}, {"hardlink", valid, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "temper-pr-report.json")
			switch tc.name {
			case "missing":
			case "symlink", "hardlink":
				if err := os.WriteFile(path+".other", []byte(tc.body), 0600); err != nil {
					t.Fatal(err)
				}
				link := os.Symlink
				if tc.name == "hardlink" {
					link = os.Link
				}
				if err := link(path+".other", path); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			report, status := readReviewReport(path, id)
			if status != tc.want || (status != "findings" && len(report.Findings) != 0) {
				t.Fatalf("%s: got %s, %d findings", tc.name, status, len(report.Findings))
			}
			if status == "findings" && (len(report.Findings) != 1 || report.Findings[0] != finding) {
				t.Fatal("lost evidence")
			}
		})
	}
}
