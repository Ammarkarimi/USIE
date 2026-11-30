package transform

import (
	"context"
	"fmt"
	"strings"

	quality "github.com/ammarkarimi/usie/services/code-quality"
)

// FindingRef is the code quality finding a proposal is meant to fix,
// copied when the fix is requested.
type FindingRef struct {
	Fingerprint string `json:"fingerprint"`
	Rule        string `json:"rule"`
	RuleName    string `json:"rule_name"`
	Category    string `json:"category"`
	Severity    string `json:"severity"`
	Path        string `json:"path"`
	StartLine   int    `json:"start_line"`
	EndLine     int    `json:"end_line"`
	Function    string `json:"function"`
	Message     string `json:"message"`
}

// FindingCheck says whether the rules still match after the change. It is
// a re-run of the same pattern rules on the changed file, not a proof that
// the underlying problem is gone.
type FindingCheck struct {
	// resolved: the rule no longer matches there. still_present: it does.
	// not_checked: the rule cannot be re-run on one file (duplication,
	// dependency advisories) or the re-check failed; Detail says why.
	Status string `json:"status"`
	Detail string `json:"detail"`
	// Introduced lists findings of the changed file that the original
	// version of the file did not have.
	Introduced []IntroducedFinding `json:"introduced"`
}

type IntroducedFinding struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Line     int    `json:"line"`
	Message  string `json:"message"`
}

// FileChecker runs the per-file quality rules on a file's content.
type FileChecker interface {
	Findings(ctx context.Context, path string, content []byte) ([]quality.Finding, error)
}

// recheckable rules are evaluated on one file at a time.
func recheckable(rule string) bool {
	return rule != quality.RuleDuplicated && rule != quality.RuleVulnerable
}

// FixRequest is the change request sent to the model for a finding.
func FixRequest(f FindingRef, rule quality.Rule) string {
	var b strings.Builder
	b.WriteString("Fix this finding of USIE's code checks with the smallest change that removes it, without changing any other behaviour.\n")
	fmt.Fprintf(&b, "Finding: %s\n", f.Message)
	fmt.Fprintf(&b, "Location: %s, line %d", f.Path, f.StartLine)
	if f.EndLine > f.StartLine {
		fmt.Fprintf(&b, " to %d", f.EndLine)
	}
	if f.Function != "" {
		fmt.Fprintf(&b, ", in %s", f.Function)
	}
	b.WriteString("\n")
	if rule.ID != "" {
		fmt.Fprintf(&b, "Rule: %s (%s). %s\n", rule.Name, rule.ID, clip(rule.Description, 1200))
		fmt.Fprintf(&b, "How to fix: %s\n", clip(rule.Remediation, 600))
	} else {
		fmt.Fprintf(&b, "Rule: %s\n", f.Rule)
	}
	b.WriteString("If the finding is a false positive, or cannot be fixed safely in the files you were given, say so instead of changing the code.")
	return clip(b.String(), maxRequestChars)
}

// checkFinding re-runs the rules on the finding's file before and after
// the change.
func (s *Service) checkFinding(ctx context.Context, f FindingRef, before map[string]string, applied *Applied) FindingCheck {
	if !recheckable(f.Rule) {
		return FindingCheck{Status: "not_checked", Detail: "This rule compares several files or uses the dependency database; analyze the repository again after applying the change to see whether the finding is gone."}
	}
	if s.Checker == nil {
		return FindingCheck{Status: "not_checked", Detail: "The analysis engine is not available to the API, so the rules could not be re-run."}
	}
	var after *string
	for _, fc := range applied.Files {
		if fc.Path == f.Path {
			if fc.Status == "deleted" {
				return FindingCheck{Status: "resolved", Detail: "The change deletes " + f.Path + "."}
			}
			c := fc.Content
			after = &c
		}
	}
	if after == nil {
		return FindingCheck{Status: "still_present", Detail: "The proposal does not change " + f.Path + "."}
	}
	old, err := s.Checker.Findings(ctx, f.Path, []byte(before[f.Path]))
	if err != nil {
		return FindingCheck{Status: "not_checked", Detail: "The original file could not be re-checked: " + err.Error()}
	}
	cur, err := s.Checker.Findings(ctx, f.Path, []byte(*after))
	if err != nil {
		return FindingCheck{Status: "not_checked", Detail: "The changed file could not be re-checked: " + err.Error()}
	}
	same := func(list []quality.Finding) (n int, exact bool) {
		for _, x := range list {
			if x.Fingerprint == f.Fingerprint {
				exact = true
			}
			if x.Rule == f.Rule && x.Function == f.Function {
				n++
			}
		}
		return n, exact
	}
	nOld, _ := same(old)
	nNew, exact := same(cur)
	where := "the file"
	if f.Function != "" {
		where = "`" + f.Function + "`"
	}
	check := FindingCheck{Introduced: []IntroducedFinding{}}
	switch {
	case exact:
		check.Status, check.Detail = "still_present", "The rule still matches the same code."
	case nNew > 0 && nNew >= nOld:
		check.Status, check.Detail = "still_present", fmt.Sprintf("The rule still matches %d time(s) in %s.", nNew, where)
	default:
		check.Status, check.Detail = "resolved", "Re-running the rules on the changed file: the rule no longer matches this code."
	}
	// A finding is introduced when its rule matches more often in its
	// function than before. Editing code inside an existing match changes
	// its fingerprint without adding a problem, so fingerprints alone would
	// over-report.
	type key struct{ rule, function string }
	known := map[string]bool{}
	countBefore := map[key]int{}
	for _, x := range old {
		known[x.Fingerprint] = true
		countBefore[key{x.Rule, x.Function}]++
	}
	countAfter := map[key]int{}
	for _, x := range cur {
		countAfter[key{x.Rule, x.Function}]++
	}
	listed := map[key]int{}
	for _, x := range cur {
		k := key{x.Rule, x.Function}
		if known[x.Fingerprint] || listed[k] >= countAfter[k]-countBefore[k] || len(check.Introduced) >= 20 {
			continue
		}
		listed[k]++
		check.Introduced = append(check.Introduced, IntroducedFinding{Rule: x.Rule, Severity: x.Severity, Line: x.StartLine, Message: clip(x.Message, 300)})
	}
	return check
}
