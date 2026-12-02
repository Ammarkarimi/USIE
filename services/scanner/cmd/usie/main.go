// usie is USIE's command-line scanner for CI pipelines and local use.
//
//	usie scan [flags] [path]     analyse a directory and report findings
//	usie rules [--format json]   print the rule catalog
//	usie version                 print the version
//
// The scan reads the code; it never runs it. It needs the usie-engine
// binary (next to this program, on PATH, or given with --engine).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/ammarkarimi/usie/services/scanner"
	analysis "github.com/ammarkarimi/usie/services/semantic-analysis"
	"github.com/ammarkarimi/usie/services/vulnerability"
)

// Exit codes.
const (
	exitOK       = 0
	exitFindings = 1
	exitUsage    = 2
	exitError    = 3
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage: usie <command> [flags]

commands:
  scan [path]   analyse a directory (default: the current directory)
  rules         print the rule catalog
  version       print the version

Run "usie scan -h" for the scan flags.
`

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch args[0] {
	case "scan":
		return scan(ctx, args[1:], stdout, stderr)
	case "rules":
		return rules(ctx, args[1:], stdout, stderr)
	case "version", "--version", "-V":
		fmt.Fprintf(stdout, "usie %s\n", version)
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	default:
		fmt.Fprintf(stderr, "usie: unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
}

// parseInterspersed parses flags that may appear before or after the
// positional arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}

func scan(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "text", "output format: text, json or sarif")
	output := fs.String("output", "", "write the report to this file instead of standard output")
	failOn := fs.String("fail-on", "critical", "exit with 1 when a bug or vulnerability has this severity or worse: blocker, critical, major, minor, info or none")
	offline := fs.Bool("offline", false, "do not check dependency versions against the OSV vulnerability database")
	noDataflow := fs.Bool("no-dataflow", false, "use the syntactic rules only, without data-flow analysis")
	engine := fs.String("engine", "", "path to the usie-engine binary")
	maxFileBytes := fs.Int64("max-file-bytes", scanner.DefaultLimits.MaxFileBytes, "files larger than this are listed but not analysed")
	timeout := fs.Duration("parse-timeout", 10*time.Second, "time limit for parsing one file")
	fs.Usage = func() {
		fmt.Fprint(stderr, "usage: usie scan [flags] [path]\n\nAnalyse a directory with USIE's rules. The code is read, never run.\n\nflags:\n")
		fs.PrintDefaults()
		fmt.Fprint(stderr, "\nexit codes: 0 passed, 1 findings at or above --fail-on, 2 usage error, 3 the scan failed\n")
	}
	positional, err := parseInterspersed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		return exitUsage
	}
	if len(positional) > 1 {
		fmt.Fprintf(stderr, "usie scan: one path at most\n")
		return exitUsage
	}
	switch *format {
	case "text", "json", "sarif":
	default:
		fmt.Fprintf(stderr, "usie scan: unknown format %q (text, json or sarif)\n", *format)
		return exitUsage
	}
	if *failOn != "none" && scanner.SeverityRank(*failOn) >= 5 {
		fmt.Fprintf(stderr, "usie scan: unknown severity %q for --fail-on\n", *failOn)
		return exitUsage
	}
	root := "."
	if len(positional) == 1 {
		root = positional[0]
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		fmt.Fprintf(stderr, "usie scan: %v\n", err)
		return exitUsage
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		fmt.Fprintf(stderr, "usie scan: %s is not a directory\n", root)
		return exitUsage
	}
	bin, err := findEngine(*engine)
	if err != nil {
		fmt.Fprintf(stderr, "usie scan: %v\n", err)
		return exitError
	}
	limits := scanner.DefaultLimits
	limits.MaxFileBytes = *maxFileBytes
	opt := scanner.Options{
		Root:   abs,
		Engine: analysis.Engine{Bin: bin, ParseTimeout: *timeout, MaxFileBytes: *maxFileBytes, NoDataflow: *noDataflow},
		Limits: limits,
	}
	if !*offline {
		opt.Vulns = &vulnerability.Checker{BaseURL: os.Getenv("USIE_OSV_URL")}
	}
	res, err := scanner.Scan(ctx, opt)
	if err != nil {
		fmt.Fprintf(stderr, "usie scan: %v\n", err)
		return exitError
	}
	report := scanner.Report{Result: res, Prefix: displayPrefix(abs), Threshold: *failOn}

	out := stdout
	if *output != "" {
		f, err := os.Create(*output)
		if err != nil {
			fmt.Fprintf(stderr, "usie scan: %v\n", err)
			return exitError
		}
		defer f.Close()
		out = f
	}
	switch *format {
	case "json":
		err = report.WriteJSON(out)
	case "sarif":
		err = report.WriteSARIF(out)
	default:
		err = report.WriteText(out)
	}
	if err != nil {
		fmt.Fprintf(stderr, "usie scan: write report: %v\n", err)
		return exitError
	}
	if *output != "" && *format != "text" {
		// Keep the human summary visible in CI logs.
		_ = report.WriteSummary(stderr)
	}
	if len(scanner.Failing(res.Findings, *failOn)) > 0 {
		return exitFindings
	}
	return exitOK
}

func rules(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "text", "output format: text or json")
	engine := fs.String("engine", "", "path to the usie-engine binary")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	bin, err := findEngine(*engine)
	if err != nil {
		fmt.Fprintf(stderr, "usie rules: %v\n", err)
		return exitError
	}
	info, err := analysis.Engine{Bin: bin}.Info(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "usie rules: %v\n", err)
		return exitError
	}
	if err := scanner.WriteRules(stdout, scanner.Catalog(info), *format); err != nil {
		fmt.Fprintf(stderr, "usie rules: %v\n", err)
		return exitError
	}
	return exitOK
}

// findEngine locates usie-engine: the flag, USIE_ENGINE_BIN, next to this
// program, then PATH.
func findEngine(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if env := os.Getenv("USIE_ENGINE_BIN"); env != "" {
		return env, nil
	}
	if self, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(self), "usie-engine")
		if st, err := os.Stat(sibling); err == nil && !st.IsDir() {
			return sibling, nil
		}
	}
	if p, err := exec.LookPath("usie-engine"); err == nil {
		return p, nil
	}
	return "", errors.New("usie-engine not found: put it next to usie or on PATH, or pass --engine")
}

// displayPrefix makes finding paths relative to the working directory when
// the scanned directory is inside it, so that `usie scan src` reports
// src/app.py, which is what CI annotations and code scanning expect.
func displayPrefix(abs string) string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(wd, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	return filepath.ToSlash(rel)
}
