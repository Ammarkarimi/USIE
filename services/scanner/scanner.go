// Package scanner analyses a directory on the local machine with the same
// rules as the server: the engine's syntax-tree and data-flow rules, the
// secret and duplication rules, and the dependency check. It needs no
// database and no account, and it never runs the code it reads. The `usie`
// command-line program and the evaluation harness use it.
package scanner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	quality "github.com/ammarkarimi/usie/services/code-quality"
	ingestion "github.com/ammarkarimi/usie/services/repository-ingestion"
	analysis "github.com/ammarkarimi/usie/services/semantic-analysis"
	"github.com/ammarkarimi/usie/services/vulnerability"
)

// Options configure a scan.
type Options struct {
	// Root is the directory to scan.
	Root   string
	Engine analysis.Engine
	// Vulns checks dependency versions; nil turns the check off.
	Vulns  *vulnerability.Checker
	Limits ingestion.ScanLimits
}

// DefaultLimits are the server's default repository limits.
var DefaultLimits = ingestion.ScanLimits{MaxFiles: 200_000, MaxBytes: 2 << 30, MaxFileBytes: 2 << 20}

// maxDuplicationLines bounds the lines compared for duplicated code, as on
// the server.
const maxDuplicationLines = 2_000_000

// Result is the outcome of a scan.
type Result struct {
	Root   string
	Engine analysis.Info
	// Rules is the full catalog; Findings reference it by rule id.
	Rules    []quality.Rule
	Findings []quality.Finding
	// Files counts every inventoried file; Parsed and ParseFailed the
	// files the engine was asked to parse.
	Files        int
	Parsed       int
	ParseFailed  int
	Dependencies DependencyStats
	Started      time.Time
	Finished     time.Time
}

type fileInfo struct {
	file     ingestion.File
	raws     []quality.Raw
	parseLng string
}

// Scan inventories the directory, runs every rule and returns the findings,
// sorted by severity, path and line.
func Scan(ctx context.Context, opt Options) (*Result, error) {
	res := &Result{Root: opt.Root, Started: time.Now().UTC()}
	info, err := opt.Engine.Info(ctx)
	if err != nil {
		return nil, fmt.Errorf("analysis engine: %w", err)
	}
	res.Engine = info
	res.Rules = Catalog(info)
	limits := opt.Limits
	if limits.MaxFiles == 0 {
		limits = DefaultLimits
	}

	manifests := ingestion.NewManifestCollector()
	manifestText := map[string][]byte{}
	dup := quality.NewDuplication(maxDuplicationLines)
	var files []*fileInfo
	_, err = ingestion.Scan(ctx, opt.Root, limits, func(f ingestion.File, content []byte) error {
		fi := &fileInfo{file: f}
		files = append(files, fi)
		if content == nil || f.Encoding == "binary" {
			return nil
		}
		if !f.Vendored && ingestion.IsManifest(f.Path) {
			manifests.Add(f.Path, content)
			manifestText[f.Path] = content
		}
		if !f.Vendored && !f.Generated {
			fi.raws = append(fi.raws, quality.ScanSecrets(f.Path, f.Category, content)...)
			if f.Category == ingestion.CategorySource && ingestion.ParserLanguage(f.Path) != "" && utf8(f) {
				dup.Add(f.Path, content)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan %s: %w", opt.Root, err)
	}
	res.Files = len(files)
	sort.Slice(files, func(i, j int) bool { return files[i].file.Path < files[j].file.Path })

	// The dependency check is network-bound; it runs while files are parsed.
	type depOut struct {
		matches map[string][]quality.Raw
		stats   DependencyStats
	}
	depCh := make(chan depOut, 1)
	go func() {
		m, s := MatchDependencies(ctx, opt.Vulns, manifests.Facts(), func(manifest string) []string {
			return strings.Split(string(bytes.ToValidUTF8(manifestText[manifest], nil)), "\n")
		})
		depCh <- depOut{m, s}
	}()

	if err := parse(ctx, opt, files, res); err != nil {
		<-depCh
		return nil, err
	}
	deps := <-depCh
	res.Dependencies = deps.stats

	dupResult := dup.Result()
	index := quality.Index(res.Rules)
	for _, fi := range files {
		raws := fi.raws
		raws = append(raws, deps.matches[fi.file.Path]...)
		if d, ok := dupResult.Files[fi.file.Path]; ok {
			raws = append(raws, d.Blocks...)
		}
		if len(raws) == 0 {
			continue
		}
		res.Findings = append(res.Findings, quality.Assemble(fi.file.Path, fi.file.Category == ingestion.CategoryTest, raws, index)...)
	}
	quality.SortFindings(res.Findings)
	res.Finished = time.Now().UTC()
	return res, nil
}

func utf8(f ingestion.File) bool { return f.Encoding == "utf-8" || f.Encoding == "utf-8-bom" }

// parse sends every parseable file to the engine and collects its rule
// matches.
func parse(ctx context.Context, opt Options, files []*fileInfo, res *Result) error {
	all := make([]string, len(files))
	for i, fi := range files {
		all[i] = fi.file.Path
	}
	cppHeaders := ingestion.CppHeaders(all)
	var requests []analysis.ParseRequest
	byID := map[string]*fileInfo{}
	for i, fi := range files {
		f := fi.file
		lang := ingestion.ParserLanguage(f.Path)
		if cppHeaders && lang == "c" && strings.HasSuffix(strings.ToLower(f.Path), ".h") {
			lang = "cpp"
		}
		if lang == "" || f.Vendored || f.Generated || f.Oversize || !utf8(f) {
			continue
		}
		fi.parseLng = lang
		id := strconv.Itoa(i)
		byID[id] = fi
		requests = append(requests, analysis.ParseRequest{ID: id, Path: f.Path, Language: lang, Source: f.Path})
	}
	return opt.Engine.Parse(ctx, opt.Root, requests, func(r analysis.ParseResult) error {
		fi := byID[r.ID]
		if r.Status != "ok" {
			res.ParseFailed++
			return nil
		}
		res.Parsed++
		var ir analysis.IRSummary
		if err := json.Unmarshal(r.IR, &ir); err != nil {
			return fmt.Errorf("engine: unreadable result for %s: %w", fi.file.Path, err)
		}
		for _, m := range ir.Findings {
			fi.raws = append(fi.raws, quality.Raw{Rule: m.Rule, StartLine: m.Span.StartLine, StartCol: m.Span.StartCol,
				EndLine: m.Span.EndLine, EndCol: m.Span.EndCol, Message: m.Message, Function: m.Function, Context: m.Context})
		}
		return nil
	})
}

// Catalog is the full rule catalog: the engine's rules and the text rules.
func Catalog(info analysis.Info) []quality.Rule {
	engine := make([]quality.Rule, 0, len(info.Rules))
	for _, r := range info.Rules {
		engine = append(engine, quality.Rule{
			ID: r.ID, Name: r.Name, Category: r.Category, Severity: r.Severity, Languages: r.Languages, CWE: r.CWE,
			Description: r.Description, Remediation: r.Remediation,
		})
	}
	return quality.Catalog(engine)
}

// SeverityRank orders severities from most (0) to least severe; unknown
// severities rank last.
func SeverityRank(s string) int {
	for i, v := range quality.Severities {
		if v == s {
			return i
		}
	}
	return len(quality.Severities)
}

// Failing returns the findings that fail a build at the given threshold:
// bugs and vulnerabilities at or above it. Hotspots and code smells are
// code to review and never fail a build. A threshold of "none" fails
// nothing.
func Failing(findings []quality.Finding, threshold string) []quality.Finding {
	if threshold == "none" {
		return nil
	}
	limit := SeverityRank(threshold)
	var out []quality.Finding
	for _, f := range findings {
		if (f.Category == "bug" || f.Category == "vulnerability") && SeverityRank(f.Severity) <= limit {
			out = append(out, f)
		}
	}
	return out
}
