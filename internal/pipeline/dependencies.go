package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	quality "github.com/ammarkarimi/usie/services/code-quality"
	orchestrator "github.com/ammarkarimi/usie/services/execution-orchestrator"
	ingestion "github.com/ammarkarimi/usie/services/repository-ingestion"
	"github.com/ammarkarimi/usie/services/vulnerability"
)

// dependencyStats is stored with the version's quality stats.
type dependencyStats struct {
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
	// reported then, and the UI says the check is unavailable.
	Error string `json:"error"`
}

type dependencyCheck struct {
	matches map[string][]quality.Raw // by manifest path
	stats   dependencyStats
}

// checkDependencies looks up exact dependency versions in the
// vulnerability database. It never fails the analysis: an unavailable
// database is recorded in the stats instead.
func (p *Pipeline) checkDependencies(ctx context.Context, job *orchestrator.Job, facts ingestion.ManifestFacts, files []*fileState) dependencyCheck {
	res := dependencyCheck{matches: map[string][]quality.Raw{}, stats: dependencyStats{Source: "off"}}
	if p.Vulns == nil {
		return res
	}
	res.stats.Source = "osv"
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
			res.stats.NotPinned++
		}
	}
	pkgs := make([]vulnerability.Package, 0, len(sources))
	for pkg := range sources {
		pkgs = append(pkgs, pkg)
	}
	res.stats.Checked = len(pkgs)
	if len(pkgs) == 0 {
		return res
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	found, err := p.Vulns.Check(checkCtx, pkgs)
	if err != nil {
		p.Log.Warn("dependency vulnerability check failed", "job_id", job.ID, "error", err)
		res.stats.Error = truncate(err.Error(), 300)
		return res
	}
	byPath := map[string]*fileState{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	lines := map[string][]string{}
	for pkg, advisories := range found {
		res.stats.Vulnerable++
		res.stats.Advisories += len(advisories)
		for _, manifest := range sources[pkg] {
			if _, ok := lines[manifest]; !ok {
				lines[manifest] = p.manifestLines(ctx, job.OrgID, byPath[manifest])
			}
			line := lineOf(lines[manifest], pkg.Name)
			for _, a := range advisories {
				res.matches[manifest] = append(res.matches[manifest], quality.Raw{
					Rule: quality.RuleVulnerable, StartLine: line, EndLine: line,
					Message:  advisoryMessage(pkg, a),
					Context:  pkg.Ecosystem + "\x00" + strings.ToLower(pkg.Name) + "\x00" + a.Key,
					Severity: severityOr(a.Severity, "major"),
				})
			}
		}
	}
	return res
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

// manifestLines reads a manifest's stored content, split into lines.
func (p *Pipeline) manifestLines(ctx context.Context, orgID string, f *fileState) []string {
	if f == nil || !f.stored {
		return nil
	}
	r, err := p.Blobs.Get(ctx, SourceKey(orgID, f.ContentHash))
	if err != nil {
		return nil
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, 64<<20))
	if err != nil {
		return nil
	}
	return strings.Split(string(bytes.ToValidUTF8(data, nil)), "\n")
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
