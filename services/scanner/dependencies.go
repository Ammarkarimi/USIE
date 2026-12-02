package scanner

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	quality "github.com/ammarkarimi/usie/services/code-quality"
	ingestion "github.com/ammarkarimi/usie/services/repository-ingestion"
	"github.com/ammarkarimi/usie/services/vulnerability"
)

// DependencyStats summarizes a dependency check. The server stores it with
// a version's quality stats.
type DependencyStats struct {
	// osv, or off when the check is disabled.
	Source string `json:"source"`
	// Exact package versions checked (declared pins and lockfile entries).
	Checked int `json:"checked"`
	// Declared dependencies without an exact version and absent from every
	// lockfile: their installed version is unknown, so they are not checked.
	NotPinned int `json:"not_pinned"`
	// Package versions with at least one advisory, and advisories in total.
	Vulnerable int `json:"vulnerable"`
	Advisories int `json:"advisories"`
	// Why the check did not complete; empty when it did. No findings are
	// reported then.
	Error string `json:"error"`
}

// MatchDependencies looks up the exact dependency versions of a project in
// the vulnerability database and returns one match per advisory, keyed by
// the manifest that declares the package. A nil checker turns the check off.
// The check never fails the caller: an unavailable database is recorded in
// the stats. lines returns a manifest's content split into lines, to point
// each match at the line that names the package.
func MatchDependencies(ctx context.Context, checker *vulnerability.Checker, facts ingestion.ManifestFacts, lines func(manifest string) []string) (map[string][]quality.Raw, DependencyStats) {
	matches := map[string][]quality.Raw{}
	stats := DependencyStats{Source: "off"}
	if checker == nil {
		return matches, stats
	}
	stats.Source = "osv"
	sources := map[vulnerability.Package][]string{}
	add := func(pkg vulnerability.Package, manifest string) {
		for _, m := range sources[pkg] {
			if m == manifest {
				return
			}
		}
		sources[pkg] = append(sources[pkg], manifest)
	}
	locked := map[[2]string]bool{}
	for _, l := range facts.Locked {
		add(vulnerability.Package{Ecosystem: l.Ecosystem, Name: l.Name, Version: l.Version}, l.ManifestPath)
		locked[[2]string{l.Ecosystem, strings.ToLower(l.Name)}] = true
	}
	for _, d := range facts.Dependencies {
		if v, ok := vulnerability.ExactVersion(d.Ecosystem, d.Requirement); ok {
			add(vulnerability.Package{Ecosystem: d.Ecosystem, Name: d.Name, Version: v}, d.ManifestPath)
		} else if !locked[[2]string{d.Ecosystem, strings.ToLower(d.Name)}] {
			stats.NotPinned++
		}
	}
	pkgs := make([]vulnerability.Package, 0, len(sources))
	for pkg := range sources {
		pkgs = append(pkgs, pkg)
	}
	stats.Checked = len(pkgs)
	if len(pkgs) == 0 {
		return matches, stats
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	found, err := checker.Check(checkCtx, pkgs)
	if err != nil {
		stats.Error = truncate(err.Error(), 300)
		return matches, stats
	}
	cached := map[string][]string{}
	for pkg, advisories := range found {
		stats.Vulnerable++
		stats.Advisories += len(advisories)
		for _, manifest := range sources[pkg] {
			if _, ok := cached[manifest]; !ok {
				cached[manifest] = lines(manifest)
			}
			line := lineOf(cached[manifest], pkg.Name)
			for _, a := range advisories {
				matches[manifest] = append(matches[manifest], quality.Raw{
					Rule: quality.RuleVulnerable, StartLine: line, EndLine: line,
					Message:  advisoryMessage(pkg, a),
					Context:  pkg.Ecosystem + "\x00" + strings.ToLower(pkg.Name) + "\x00" + a.Key,
					Severity: severityOr(a.Severity, "major"),
				})
			}
		}
	}
	return matches, stats
}

func severityOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func advisoryMessage(pkg vulnerability.Package, a vulnerability.Advisory) string {
	others := []string{}
	for _, id := range a.IDs {
		if id != a.Key && len(others) < 3 {
			others = append(others, id)
		}
	}
	ids := a.Key
	if len(others) > 0 {
		ids += " (" + strings.Join(others, ", ") + ")"
	}
	fix := "No fixed version is listed."
	if len(a.Fixed) > 0 {
		fix = "Fixed in " + strings.Join(a.Fixed, ", ") + "."
	}
	rating := ""
	if a.Severity == "" {
		rating = " The advisory has no severity rating."
	}
	return fmt.Sprintf("%s %s is affected by %s: %s %s%s %s", pkg.Name, pkg.Version, ids, strings.TrimSuffix(a.Summary, "."), fix, rating, a.URL)
}

// lineOf finds the line that names a package, preferring a quoted name.
func lineOf(lines []string, name string) int {
	quoted := regexp.MustCompile(`["'/]` + regexp.QuoteMeta(name) + `["'@]`)
	word := regexp.MustCompile(`(^|[^A-Za-z0-9_.\-])` + regexp.QuoteMeta(name) + `($|[^A-Za-z0-9_\-])`)
	for _, re := range []*regexp.Regexp{quoted, word} {
		for i, l := range lines {
			if re.MatchString(l) {
				return i + 1
			}
		}
	}
	return 1
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
