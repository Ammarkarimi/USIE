// Package report computes the views of an analyzed version that more than
// one consumer needs: the code quality summary with its gate (shown in the
// interface and posted to pull requests) and the file comparison between
// two versions (for change impact).
package report

import (
	"context"
	"encoding/json"
	"math"
	"sort"

	"github.com/ammarkarimi/usie/internal/store"
	quality "github.com/ammarkarimi/usie/services/code-quality"
)

// QualityStats is the part of a version's stats written by the quality step.
type QualityStats struct {
	Functions          int     `json:"functions"`
	Complexity         int     `json:"complexity"`
	MaxComplexity      int     `json:"max_complexity"`
	ComparedLines      int     `json:"duplication_compared_lines"`
	DuplicatedLines    int     `json:"duplicated_lines"`
	DuplicatedBlocks   int     `json:"duplicated_blocks"`
	DuplicationSkipped bool    `json:"duplication_skipped"`
	BaselineVersionID  *string `json:"baseline_version_id"`
	Dependencies       struct {
		Source     string `json:"source"`
		Checked    int    `json:"checked"`
		NotPinned  int    `json:"not_pinned"`
		Vulnerable int    `json:"vulnerable"`
		Advisories int    `json:"advisories"`
		Error      string `json:"error"`
	} `json:"dependencies"`
}

type CategorySummary struct {
	Open       int            `json:"open"`
	New        int            `json:"new"`
	Reviewed   int            `json:"reviewed"`
	BySeverity map[string]int `json:"by_severity"`
}

type RuleCount struct {
	Rule     string `json:"rule"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Severity string `json:"severity"`
	Count    int    `json:"count"`
}

// Summary is the code quality summary of one version. Counts of open
// findings exclude reviewed ones and are computed when read.
type Summary struct {
	VersionID         string                      `json:"version_id"`
	Available         bool                        `json:"available"`
	Reason            string                      `json:"reason,omitempty"`
	BaselineVersionID *string                     `json:"baseline_version_id,omitempty"`
	Gate              *quality.GateResult         `json:"gate,omitempty"`
	Categories        map[string]*CategorySummary `json:"categories,omitempty"`
	Grades            map[string]string           `json:"grades,omitempty"`
	HotspotsReviewed  *float64                    `json:"hotspots_reviewed_percent,omitempty"`
	Metrics           map[string]any              `json:"metrics,omitempty"`
	Rules             []RuleCount                 `json:"rules,omitempty"`
	Dependencies      any                         `json:"dependencies,omitempty"`
}

// GateConditions returns a repository's gate and whether it is the default.
func GateConditions(ctx context.Context, st *store.Store, orgID, repoID string) ([]quality.Condition, bool, error) {
	raw, err := st.QualityGate(ctx, orgID, repoID)
	if err != nil {
		return nil, false, err
	}
	if raw == nil {
		return quality.DefaultGate(), true, nil
	}
	var conds []quality.Condition
	if err := json.Unmarshal(raw, &conds); err != nil {
		return nil, false, err
	}
	return conds, false, nil
}

// QualitySummary computes the summary of an analyzed version.
func QualitySummary(ctx context.Context, st *store.Store, orgID string, v store.Version, catalog []quality.Rule) (Summary, error) {
	var stats struct {
		Quality *QualityStats `json:"quality"`
	}
	if len(v.Stats) > 0 {
		if err := json.Unmarshal(v.Stats, &stats); err != nil {
			return Summary{}, err
		}
	}
	if stats.Quality == nil {
		return Summary{VersionID: v.ID, Reason: "This version was analyzed before code quality checks existed. Analyze the repository again to check it."}, nil
	}
	q := stats.Quality
	counts, err := st.FindingCounts(ctx, orgID, v.ID)
	if err != nil {
		return Summary{}, err
	}
	rules := quality.Index(catalog)
	cats := map[string]*CategorySummary{}
	for _, c := range quality.Categories {
		cats[c] = &CategorySummary{BySeverity: map[string]int{}}
	}
	measures := map[string]float64{}
	byRule := map[string]int{}
	for _, c := range counts {
		cs := cats[c.Category]
		if cs == nil {
			continue
		}
		if c.Status != "open" {
			cs.Reviewed += c.Count
			continue
		}
		cs.Open += c.Count
		cs.BySeverity[c.Severity] += c.Count
		byRule[c.Rule] += c.Count
		if c.IsNew {
			cs.New += c.Count
		}
		switch c.Severity {
		case "blocker":
			measures["blocker_findings"] += float64(c.Count)
		case "critical":
			measures["critical_findings"] += float64(c.Count)
		}
	}
	plural := map[string]string{"bug": "bugs", "vulnerability": "vulnerabilities", "hotspot": "hotspots", "smell": "smells"}
	for c, cs := range cats {
		measures[plural[c]] = float64(cs.Open)
		measures["new_"+plural[c]] = float64(cs.New)
	}
	var dupPercent *float64
	if q.ComparedLines > 0 && !q.DuplicationSkipped {
		pct := math.Round(float64(q.DuplicatedLines)/float64(q.ComparedLines)*1000) / 10
		dupPercent = &pct
		measures["duplicated_lines_percent"] = pct
	}
	conds, isDefault, err := GateConditions(ctx, st, orgID, v.RepositoryID)
	if err != nil {
		return Summary{}, err
	}
	gate := quality.Evaluate(conds, measures, q.BaselineVersionID != nil)
	gate.Default = isDefault

	top := make([]RuleCount, 0, len(byRule))
	for id, n := range byRule {
		rc := RuleCount{Rule: id, Count: n}
		if rule, ok := rules[id]; ok {
			rc.Name, rc.Category, rc.Severity = rule.Name, rule.Category, rule.Severity
		}
		top = append(top, rc)
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].Count != top[j].Count {
			return top[i].Count > top[j].Count
		}
		return top[i].Rule < top[j].Rule
	})
	hot := cats["hotspot"]
	var reviewedPct *float64
	if total := hot.Open + hot.Reviewed; total > 0 {
		pct := math.Round(float64(hot.Reviewed)/float64(total)*1000) / 10
		reviewedPct = &pct
	}
	return Summary{
		VersionID: v.ID, Available: true, BaselineVersionID: q.BaselineVersionID, Gate: &gate, Categories: cats,
		Grades: map[string]string{
			"reliability":     quality.SeverityGrade(cats["bug"].BySeverity),
			"security":        quality.SeverityGrade(cats["vulnerability"].BySeverity),
			"security_review": quality.ReviewGrade(hot.Reviewed, hot.Open+hot.Reviewed),
		},
		HotspotsReviewed: reviewedPct,
		Metrics: map[string]any{
			"functions": q.Functions, "complexity": q.Complexity, "max_complexity": q.MaxComplexity,
			"duplication_compared_lines": q.ComparedLines, "duplicated_lines": q.DuplicatedLines,
			"duplicated_blocks": q.DuplicatedBlocks, "duplicated_lines_percent": dupPercent,
			"duplication_skipped": q.DuplicationSkipped,
		},
		Rules:        top,
		Dependencies: q.Dependencies,
	}, nil
}

func jsonUnmarshal(raw []byte, v any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}
