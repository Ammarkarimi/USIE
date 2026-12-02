package scanner

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"

	quality "github.com/ammarkarimi/usie/services/code-quality"
)

// ToolName is the SARIF tool name; scorers recognise results by it.
const ToolName = "USIE"

// InformationURI points at the project.
const InformationURI = "https://github.com/ammarkarimi/usie"

// Report renders a result. Prefix is joined in front of every finding path,
// so that paths are relative to the directory the user expects (for
// example the repository root when a subdirectory was scanned).
type Report struct {
	*Result
	Prefix    string
	Threshold string
}

func (r Report) path(p string) string {
	if r.Prefix == "" || r.Prefix == "." {
		return p
	}
	return path.Join(r.Prefix, p)
}

func (r Report) ruleIndex() map[string]quality.Rule { return quality.Index(r.Rules) }

// ---- text ------------------------------------------------------------------

// WriteText writes findings grouped by file, then a summary.
func (r Report) WriteText(w io.Writer) error {
	ew := &errWriter{w: w}
	rules := r.ruleIndex()
	byPath := map[string][]quality.Finding{}
	var paths []string
	for _, f := range r.Findings {
		if _, ok := byPath[f.Path]; !ok {
			paths = append(paths, f.Path)
		}
		byPath[f.Path] = append(byPath[f.Path], f)
	}
	sort.Strings(paths)
	for _, p := range paths {
		fs := byPath[p]
		sort.SliceStable(fs, func(i, j int) bool { return fs[i].StartLine < fs[j].StartLine })
		ew.printf("%s\n", r.path(p))
		for _, f := range fs {
			cwe := ""
			if rule, ok := rules[f.Rule]; ok && len(rule.CWE) > 0 {
				cwe = " CWE-" + strconv.Itoa(rule.CWE[0])
			}
			ew.printf("  %d:%d  %-8s  %-13s  %s%s  %s\n", f.StartLine, f.StartCol+1, f.Severity, f.Category, f.Rule, cwe, oneLine(f.Message))
		}
		ew.printf("\n")
	}
	if ew.err != nil {
		return ew.err
	}
	return r.WriteSummary(w)
}

// WriteSummary writes the counts and the pass or fail result.
func (r Report) WriteSummary(w io.Writer) error {
	ew := &errWriter{w: w}
	ew.printf("%s %s scanned %d files (%d parsed", ToolName, r.Engine.Version, r.Files, r.Parsed)
	if r.ParseFailed > 0 {
		ew.printf(", %d could not be parsed", r.ParseFailed)
	}
	ew.printf(") in %s.\n", r.Finished.Sub(r.Started).Round(10e6))
	ew.printf("%s\n", summaryLine(r.Findings))
	switch d := r.Dependencies; {
	case d.Source == "off":
		ew.printf("Dependencies: not checked (offline).\n")
	case d.Error != "":
		ew.printf("Dependencies: not checked, the vulnerability database could not be queried: %s\n", d.Error)
	default:
		ew.printf("Dependencies: %d exact versions checked with OSV, %d vulnerable (%d advisories).\n", d.Checked, d.Vulnerable, d.Advisories)
	}
	failing := Failing(r.Findings, r.Threshold)
	if r.Threshold == "none" {
		ew.printf("Result: not gated (--fail-on none).\n")
	} else if len(failing) > 0 {
		ew.printf("Result: FAILED, %d bugs or vulnerabilities at or above %s (--fail-on %s).\n", len(failing), r.Threshold, r.Threshold)
	} else {
		ew.printf("Result: passed, no bugs or vulnerabilities at or above %s.\n", r.Threshold)
	}
	return ew.err
}

func summaryLine(findings []quality.Finding) string {
	if len(findings) == 0 {
		return "No findings."
	}
	byCat := map[string]map[string]int{}
	for _, f := range findings {
		if byCat[f.Category] == nil {
			byCat[f.Category] = map[string]int{}
		}
		byCat[f.Category][f.Severity]++
	}
	names := map[string]string{"bug": "bugs", "vulnerability": "vulnerabilities", "hotspot": "security hotspots", "smell": "code smells"}
	var parts []string
	for _, c := range quality.Categories {
		sev := byCat[c]
		if len(sev) == 0 {
			continue
		}
		total := 0
		var detail []string
		for _, s := range quality.Severities {
			if n := sev[s]; n > 0 {
				total += n
				detail = append(detail, fmt.Sprintf("%d %s", n, s))
			}
		}
		parts = append(parts, fmt.Sprintf("%d %s (%s)", total, names[c], strings.Join(detail, ", ")))
	}
	return fmt.Sprintf("%d findings: %s.", len(findings), strings.Join(parts, ", "))
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) printf(format string, args ...any) {
	if e.err == nil {
		_, e.err = fmt.Fprintf(e.w, format, args...)
	}
}

// ---- JSON ------------------------------------------------------------------

type jsonFinding struct {
	Rule        string `json:"rule"`
	CWE         []int  `json:"cwe"`
	Category    string `json:"category"`
	Severity    string `json:"severity"`
	Path        string `json:"path"`
	StartLine   int    `json:"start_line"`
	StartCol    int    `json:"start_col"`
	EndLine     int    `json:"end_line"`
	EndCol      int    `json:"end_col"`
	Message     string `json:"message"`
	Function    string `json:"function,omitempty"`
	Fingerprint string `json:"fingerprint"`
	InTest      bool   `json:"in_test"`
}

// WriteJSON writes the result as one JSON document.
func (r Report) WriteJSON(w io.Writer) error {
	rules := r.ruleIndex()
	findings := make([]jsonFinding, 0, len(r.Findings))
	for _, f := range r.Findings {
		cwe := rules[f.Rule].CWE
		if cwe == nil {
			cwe = []int{}
		}
		findings = append(findings, jsonFinding{Rule: f.Rule, CWE: cwe, Category: f.Category, Severity: f.Severity, Path: r.path(f.Path),
			StartLine: f.StartLine, StartCol: f.StartCol, EndLine: f.EndLine, EndCol: f.EndCol, Message: f.Message,
			Function: f.Function, Fingerprint: f.Fingerprint, InTest: f.InTest})
	}
	doc := map[string]any{
		"tool":         map[string]any{"name": ToolName, "version": r.Engine.Version},
		"started_at":   r.Started,
		"finished_at":  r.Finished,
		"files":        r.Files,
		"parsed":       r.Parsed,
		"parse_failed": r.ParseFailed,
		"dependencies": r.Dependencies,
		"threshold":    r.Threshold,
		"failing":      len(Failing(r.Findings, r.Threshold)),
		"findings":     findings,
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

// ---- SARIF -----------------------------------------------------------------

// SARIF 2.1.0, with the conventions GitHub code scanning reads: CWE tags as
// external/cwe/cwe-N, security-severity on security rules, and partial
// fingerprints so an alert keeps its identity when lines move.

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool        sarifTool         `json:"tool"`
	Invocations []sarifInvocation `json:"invocations"`
	Results     []sarifResult     `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name            string      `json:"name"`
	Version         string      `json:"version"`
	SemanticVersion string      `json:"semanticVersion"`
	InformationURI  string      `json:"informationUri"`
	Rules           []sarifRule `json:"rules"`
}

type sarifText struct {
	Text string `json:"text"`
}

type sarifRule struct {
	ID                   string         `json:"id"`
	Name                 string         `json:"name"`
	ShortDescription     sarifText      `json:"shortDescription"`
	FullDescription      sarifText      `json:"fullDescription"`
	Help                 sarifText      `json:"help"`
	DefaultConfiguration map[string]any `json:"defaultConfiguration"`
	Properties           map[string]any `json:"properties"`
}

type sarifInvocation struct {
	ExecutionSuccessful bool   `json:"executionSuccessful"`
	StartTimeUTC        string `json:"startTimeUtc"`
	EndTimeUTC          string `json:"endTimeUtc"`
}

type sarifResult struct {
	RuleID              string            `json:"ruleId"`
	RuleIndex           int               `json:"ruleIndex"`
	Level               string            `json:"level"`
	Message             sarifText         `json:"message"`
	Locations           []sarifLocation   `json:"locations"`
	PartialFingerprints map[string]string `json:"partialFingerprints"`
	Properties          map[string]any    `json:"properties"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysical `json:"physicalLocation"`
}

type sarifPhysical struct {
	ArtifactLocation sarifArtifact `json:"artifactLocation"`
	Region           sarifRegion   `json:"region"`
}

type sarifArtifact struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine   int `json:"startLine"`
	StartColumn int `json:"startColumn,omitempty"`
	EndLine     int `json:"endLine,omitempty"`
	EndColumn   int `json:"endColumn,omitempty"`
}

// level maps a severity to a SARIF level.
func level(severity string) string {
	switch severity {
	case "blocker", "critical":
		return "error"
	case "major":
		return "warning"
	default:
		return "note"
	}
}

// securitySeverity is GitHub's numeric rating (critical >= 9, high >= 7,
// medium >= 4, low below).
var securitySeverity = map[string]string{"blocker": "9.5", "critical": "8.0", "major": "5.5", "minor": "3.0", "info": "1.0"}

func sarifRuleOf(r quality.Rule) sarifRule {
	tags := []string{}
	switch r.Category {
	case "vulnerability", "hotspot":
		tags = append(tags, "security")
	case "bug":
		tags = append(tags, "correctness")
	case "smell":
		tags = append(tags, "maintainability")
	}
	for _, c := range r.CWE {
		tags = append(tags, "external/cwe/cwe-"+strconv.Itoa(c))
	}
	props := map[string]any{"tags": tags, "category": r.Category}
	if r.Category == "vulnerability" || r.Category == "hotspot" {
		props["security-severity"] = securitySeverity[r.Severity]
	}
	return sarifRule{
		ID: r.ID, Name: r.Name,
		ShortDescription:     sarifText{r.Name},
		FullDescription:      sarifText{r.Description},
		Help:                 sarifText{r.Description + "\n\nHow to fix: " + r.Remediation},
		DefaultConfiguration: map[string]any{"level": level(r.Severity)},
		Properties:           props,
	}
}

// WriteSARIF writes a SARIF 2.1.0 log with one run.
func (r Report) WriteSARIF(w io.Writer) error {
	rules := make([]sarifRule, 0, len(r.Rules))
	index := map[string]int{}
	for i, rule := range r.Rules {
		index[rule.ID] = i
		rules = append(rules, sarifRuleOf(rule))
	}
	results := make([]sarifResult, 0, len(r.Findings))
	for _, f := range r.Findings {
		region := sarifRegion{StartLine: max(f.StartLine, 1)}
		if f.StartCol >= 0 && f.EndLine >= f.StartLine && f.EndLine > 0 {
			region.StartColumn = f.StartCol + 1
			region.EndLine = f.EndLine
			if f.EndCol > 0 {
				region.EndColumn = f.EndCol + 1
			}
		}
		results = append(results, sarifResult{
			RuleID: f.Rule, RuleIndex: index[f.Rule], Level: level(f.Severity),
			Message:             sarifText{oneLine(f.Message)},
			Locations:           []sarifLocation{{sarifPhysical{sarifArtifact{r.path(f.Path)}, region}}},
			PartialFingerprints: map[string]string{"usie/v1": f.Fingerprint},
			Properties:          map[string]any{"severity": f.Severity, "category": f.Category, "inTest": f.InTest},
		})
	}
	log := sarifLog{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs: []sarifRun{{
			Tool: sarifTool{sarifDriver{Name: ToolName, Version: r.Engine.Version, SemanticVersion: r.Engine.Version,
				InformationURI: InformationURI, Rules: rules}},
			Invocations: []sarifInvocation{{ExecutionSuccessful: true,
				StartTimeUTC: r.Started.Format("2006-01-02T15:04:05.000Z07:00"), EndTimeUTC: r.Finished.Format("2006-01-02T15:04:05.000Z07:00")}},
			Results: results,
		}},
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(log)
}

// WriteRules prints the rule catalog as a table or as JSON.
func WriteRules(w io.Writer, rules []quality.Rule, format string) error {
	if format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rules)
	}
	ew := &errWriter{w: w}
	for _, r := range rules {
		cwe := make([]string, len(r.CWE))
		for i, c := range r.CWE {
			cwe[i] = "CWE-" + strconv.Itoa(c)
		}
		ew.printf("%-30s %-13s %-8s %-18s %s\n", r.ID, r.Category, r.Severity, strings.Join(cwe, ","), r.Name)
	}
	return ew.err
}

// ---- GitHub Actions annotations -------------------------------------------

// maxAnnotations bounds the workflow commands written; GitHub shows only the
// first few of each kind on a pull request anyway.
const maxAnnotations = 50

// WriteAnnotations writes GitHub Actions workflow commands (::error and
// ::warning) for bugs, vulnerabilities and hotspots, most severe first, so
// that they appear on the changed lines of a pull request.
func (r Report) WriteAnnotations(w io.Writer) error {
	ew := &errWriter{w: w}
	n := 0
	for _, f := range r.Findings {
		if f.Category == "smell" {
			continue
		}
		if n >= maxAnnotations {
			break
		}
		n++
		kind := "notice"
		switch f.Severity {
		case "blocker", "critical":
			kind = "error"
		case "major":
			kind = "warning"
		}
		props := fmt.Sprintf("file=%s,line=%d", escapeProperty(r.path(f.Path)), max(f.StartLine, 1))
		if f.EndLine >= f.StartLine && f.EndLine > 0 {
			props += fmt.Sprintf(",endLine=%d", f.EndLine)
		}
		props += ",title=" + escapeProperty("USIE "+f.Rule)
		ew.printf("::%s %s::%s\n", kind, props, escapeData(oneLine(f.Message)))
	}
	return ew.err
}

func escapeData(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

func escapeProperty(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C").Replace(s)
}
