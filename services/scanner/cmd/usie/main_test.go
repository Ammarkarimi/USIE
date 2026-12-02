package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func engineBin(t *testing.T) string {
	t.Helper()
	if bin := os.Getenv("USIE_ENGINE_BIN"); bin != "" {
		return bin
	}
	for _, profile := range []string{"release", "debug"} {
		bin, _ := filepath.Abs(filepath.Join("..", "..", "..", "..", "engines", "target", profile, "usie-engine"))
		if _, err := os.Stat(bin); err == nil {
			return bin
		}
	}
	t.Skip("usie-engine binary not built (run `cargo build --release` in engines/)")
	return ""
}

func TestUsage(t *testing.T) {
	ctx := context.Background()
	var out, errOut bytes.Buffer
	cases := map[string][]string{
		"no command":      {},
		"unknown command": {"frobnicate"},
		"unknown format":  {"scan", "--format", "xml", "."},
		"unknown fail-on": {"scan", "--fail-on", "severe", "."},
		"two paths":       {"scan", "a", "b"},
		"not a directory": {"scan", "/does/not/exist"},
	}
	for name, args := range cases {
		if code := run(ctx, args, &out, &errOut); code != exitUsage {
			t.Errorf("%s: exit %d, want %d (%s)", name, code, exitUsage, errOut.String())
		}
	}
	if code := run(ctx, []string{"version"}, &out, &errOut); code != exitOK || !strings.HasPrefix(out.String(), "usie ") {
		t.Errorf("version: %d %q", code, out.String())
	}
}

func TestScanExitCodesAndOutputs(t *testing.T) {
	t.Setenv("USIE_ENGINE_BIN", engineBin(t))
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "db.py"), []byte("def q(cur, n):\n    cur.execute(\"SELECT * FROM t WHERE n = '%s'\" % n)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run(ctx, []string{"scan", root, "--offline"}, &out, &errOut); code != exitFindings {
		t.Fatalf("exit %d, want %d: %s %s", code, exitFindings, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "sql-injection") {
		t.Errorf("text report: %s", out.String())
	}

	out.Reset()
	if code := run(ctx, []string{"scan", "--offline", "--fail-on", "none", root}, &out, &errOut); code != exitOK {
		t.Errorf("--fail-on none: exit %d", code)
	}

	// SARIF to a file, flags after the path; the summary goes to stderr.
	sarif := filepath.Join(t.TempDir(), "out.sarif")
	errOut.Reset()
	if code := run(ctx, []string{"scan", root, "--offline", "--format", "sarif", "--output", sarif}, &out, &errOut); code != exitFindings {
		t.Fatalf("sarif: exit %d: %s", code, errOut.String())
	}
	data, err := os.ReadFile(sarif)
	if err != nil {
		t.Fatal(err)
	}
	var log map[string]any
	if err := json.Unmarshal(data, &log); err != nil || log["version"] != "2.1.0" {
		t.Errorf("sarif file: %v %v", err, log["version"])
	}
	if !strings.Contains(errOut.String(), "Result: FAILED") {
		t.Errorf("summary on stderr: %q", errOut.String())
	}

	// The rule catalog.
	out.Reset()
	if code := run(ctx, []string{"rules", "--format", "json"}, &out, &errOut); code != exitOK {
		t.Fatalf("rules: exit %d", code)
	}
	var rules []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rules); err != nil || len(rules) < 20 {
		t.Errorf("rules: %v, %d", err, len(rules))
	}
}
