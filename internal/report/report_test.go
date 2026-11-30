package report

import (
	"strings"
	"testing"

	"github.com/ammarkarimi/usie/internal/store"
	quality "github.com/ammarkarimi/usie/services/code-quality"
)

func TestRenderWithoutBaselineAndOnFailure(t *testing.T) {
	gate := quality.Evaluate(quality.DefaultGate(), map[string]float64{}, false)
	cats := map[string]*CategorySummary{}
	for _, c := range quality.Categories {
		cats[c] = &CategorySummary{BySeverity: map[string]int{}}
	}
	out := Render(Input{Summary: Summary{Available: true, Gate: &gate, Categories: cats}})
	if out.Conclusion != "success" || !strings.Contains(out.Summary, "no analysis of the base branch yet") || !strings.Contains(out.Summary, "no baseline") {
		t.Errorf("no baseline: %+v", out)
	}
	if !strings.HasPrefix(out.Comment, CommentMarker) {
		t.Error("comment marker")
	}
	failed := Render(Input{AnalysisError: "clone: repository not found"})
	if failed.Conclusion != "neutral" || !strings.Contains(failed.Summary, "repository not found") || failed.Comment != "" {
		t.Errorf("analysis error: %+v", failed)
	}
	many := make([]store.FindingRow, 80)
	for i := range many {
		many[i] = store.FindingRow{Rule: "r", Category: "bug", Severity: "minor", Path: "a.py", StartLine: i + 1, Message: "m | with pipe"}
	}
	many[79].Severity = "blocker"
	failGate := quality.Evaluate(quality.DefaultGate(), map[string]float64{"new_bugs": 80}, true)
	cats["bug"].New = 80
	out = Render(Input{HasBaseline: true, BaseRef: "main", Summary: Summary{Available: true, Gate: &failGate, Categories: cats}, NewFindings: many, NewTotal: 80})
	if len(out.Annotations) != 50 || out.Annotations[0].Level != "failure" {
		t.Errorf("annotations are capped at 50, most severe first: %d %v", len(out.Annotations), out.Annotations[0])
	}
	if !strings.Contains(out.Summary, "**New in this pull request:** 80 bugs.") || !strings.Contains(out.Text, `m \| with pipe`) {
		t.Errorf("summary/text: %s", out.Summary)
	}
}
