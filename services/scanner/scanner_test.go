package scanner

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	quality "github.com/ammarkarimi/usie/services/code-quality"
	analysis "github.com/ammarkarimi/usie/services/semantic-analysis"
)

// engineBin locates a built engine; the scanner's tests need the real one.
func engineBin(t *testing.T) string {
	t.Helper()
	if bin := os.Getenv("USIE_ENGINE_BIN"); bin != "" {
		return bin
	}
	for _, profile := range []string{"release", "debug"} {
		bin, _ := filepath.Abs(filepath.Join("..", "..", "engines", "target", profile, "usie-engine"))
		if _, err := os.Stat(bin); err == nil {
			return bin
		}
	}
	t.Skip("usie-engine binary not built (run `cargo build --release` in engines/)")
	return ""
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// project is a small repository with one finding of each source: an engine
// rule, a text rule, and code that must be skipped.
func project(t *testing.T) string {
	root := t.TempDir()
	write(t, root, "app/db.py", `import sqlite3

def find(conn, name):
    cur = conn.cursor()
    cur.execute(f"SELECT * FROM users WHERE name = '{name}'")
    return cur.fetchall()
`)
	write(t, root, "app/settings.py", "DB_PASSWORD_HINT = 1\ndb_password = \"Xq7#pL2vRt9z\"\n")
	write(t, root, "requirements.txt", "flask==2.2.2\n")
	// Vendored code is inventoried but not checked.
	write(t, root, "node_modules/lib/index.js", "eval(input)\n")
	return root
}

func TestScanAndReports(t *testing.T) {
	root := project(t)
	res, err := Scan(context.Background(), Options{Root: root, Engine: analysis.Engine{Bin: engineBin(t), ParseTimeout: 10 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	byRule := map[string]quality.Finding{}
	for _, f := range res.Findings {
		byRule[f.Rule] = f
		if strings.HasPrefix(f.Path, "node_modules/") {
			t.Errorf("vendored file reported: %+v", f)
		}
	}
	sql, ok := byRule["sql-injection"]
	if !ok || sql.Path != "app/db.py" || sql.StartLine != 5 || sql.Category != "vulnerability" {
		t.Fatalf("sql-injection finding: %+v (all: %+v)", sql, res.Findings)
	}
	if f, ok := byRule["hardcoded-password"]; !ok || f.Path != "app/settings.py" || f.StartLine != 2 {
		t.Errorf("hardcoded-password finding: %+v", f)
	}
	if res.Dependencies.Source != "off" || res.Parsed != 2 {
		t.Errorf("dependencies %+v, parsed %d", res.Dependencies, res.Parsed)
	}
	if got := len(Failing(res.Findings, "critical")); got != 2 {
		t.Errorf("failing at critical: %d", got)
	}

	// JSON carries each finding's CWE.
	var buf bytes.Buffer
	if err := (Report{Result: res, Threshold: "critical"}).WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Tool     map[string]string `json:"tool"`
		Failing  int               `json:"failing"`
		Findings []jsonFinding     `json:"findings"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Tool["name"] != "USIE" || doc.Failing != 2 {
		t.Errorf("json header: %+v failing %d", doc.Tool, doc.Failing)
	}
	for _, f := range doc.Findings {
		if f.Rule == "sql-injection" && (len(f.CWE) == 0 || f.CWE[0] != 89) {
			t.Errorf("sql-injection cwe: %v", f.CWE)
		}
	}

	// SARIF: rules with CWE tags and security severity, results with a
	// region, a fingerprint and the display prefix.
	buf.Reset()
	if err := (Report{Result: res, Prefix: "service", Threshold: "critical"}).WriteSARIF(&buf); err != nil {
		t.Fatal(err)
	}
	var log sarifLog
	if err := json.Unmarshal(buf.Bytes(), &log); err != nil {
		t.Fatal(err)
	}
	if log.Version != "2.1.0" || len(log.Runs) != 1 || log.Runs[0].Tool.Driver.Name != "USIE" {
		t.Fatalf("sarif header: %+v", log)
	}
	run := log.Runs[0]
	var found bool
	for _, r := range run.Results {
		if r.RuleID != "sql-injection" {
			continue
		}
		found = true
		rule := run.Tool.Driver.Rules[r.RuleIndex]
		tags, _ := rule.Properties["tags"].([]any)
		if rule.ID != "sql-injection" || !contains(tags, "external/cwe/cwe-89") || !contains(tags, "security") || rule.Properties["security-severity"] != "8.0" {
			t.Errorf("rule: %+v", rule)
		}
		loc := r.Locations[0].PhysicalLocation
		if loc.ArtifactLocation.URI != "service/app/db.py" || loc.Region.StartLine != 5 || loc.Region.StartColumn < 1 {
			t.Errorf("location: %+v", loc)
		}
		if r.Level != "error" || r.PartialFingerprints["usie/v1"] != sql.Fingerprint {
			t.Errorf("result: %+v", r)
		}
	}
	if !found {
		t.Error("no sql-injection result in SARIF")
	}

	// Text: one line per finding, then the summary and the result.
	buf.Reset()
	if err := (Report{Result: res, Threshold: "critical"}).WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	for _, want := range []string{"app/db.py\n", "5:", "sql-injection CWE-89", "Dependencies: not checked (offline).", "Result: FAILED, 2 bugs or vulnerabilities at or above critical"} {
		if !strings.Contains(text, want) {
			t.Errorf("text output lacks %q:\n%s", want, text)
		}
	}
}

func TestAnnotations(t *testing.T) {
	res := &Result{Findings: []quality.Finding{
		{Rule: "sql-injection", Category: "vulnerability", Severity: "critical", Path: "app/db.py", StartLine: 5, EndLine: 5, Message: "50% of a query, built: here\nnext"},
		{Rule: "weak-random", Category: "hotspot", Severity: "major", Path: "app/a,b.py", StartLine: 2, EndLine: 2, Message: "predictable"},
		{Rule: "function-length", Category: "smell", Severity: "minor", Path: "app/x.py", StartLine: 1, Message: "long"},
	}}
	var buf bytes.Buffer
	if err := (Report{Result: res, Prefix: "svc"}).WriteAnnotations(&buf); err != nil {
		t.Fatal(err)
	}
	want := "::error file=svc/app/db.py,line=5,endLine=5,title=USIE sql-injection::50%25 of a query, built: here next\n" +
		"::warning file=svc/app/a%2Cb.py,line=2,endLine=2,title=USIE weak-random::predictable\n"
	if buf.String() != want {
		t.Errorf("annotations:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func contains(list []any, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestFailing(t *testing.T) {
	fs := []quality.Finding{
		{Rule: "a", Category: "vulnerability", Severity: "major"},
		{Rule: "b", Category: "bug", Severity: "critical"},
		{Rule: "c", Category: "hotspot", Severity: "blocker"},
		{Rule: "d", Category: "smell", Severity: "blocker"},
	}
	for threshold, want := range map[string]int{"blocker": 0, "critical": 1, "major": 2, "info": 2, "none": 0} {
		if got := len(Failing(fs, threshold)); got != want {
			t.Errorf("Failing(%s) = %d, want %d", threshold, got, want)
		}
	}
}
