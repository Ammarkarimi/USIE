package report

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/ammarkarimi/usie/internal/store"
	impact "github.com/ammarkarimi/usie/services/change-impact"
	quality "github.com/ammarkarimi/usie/services/code-quality"
	orchestrator "github.com/ammarkarimi/usie/services/execution-orchestrator"
	githubapp "github.com/ammarkarimi/usie/services/github"
	graph "github.com/ammarkarimi/usie/services/knowledge-graph"
)

// CommentMarker identifies USIE's pull request comment.
const CommentMarker = "<!-- usie:pull-request-report -->"

// Reporter posts the result of a pull request analysis to GitHub: a check
// run (pass or fail by the quality gate, with annotations on new findings)
// and one comment per pull request that later analyses edit.
type Reporter struct {
	Store     *store.Store
	GitHub    *githubapp.Client
	Graph     graph.Store
	Comparer  Comparer
	Catalog   func() []quality.Rule
	PublicURL string
	Log       *slog.Logger
}

// Input is everything a report is made of.
type Input struct {
	RepoName      string
	BaseRef       string
	HasBaseline   bool
	Summary       Summary
	NewFindings   []store.FindingRow
	NewTotal      int
	Impact        *impact.Result
	ImpactNote    string
	QualityURL    string
	ImpactURL     string
	AnalysisError string
}

// Rendered is the check run output and the comment body.
type Rendered struct {
	Conclusion  string
	Title       string
	Summary     string
	Text        string
	Annotations []githubapp.Annotation
	Comment     string
}

func (r *Reporter) url(path string) string {
	if r.PublicURL == "" {
		return ""
	}
	return strings.TrimRight(r.PublicURL, "/") + path
}

// Handle is the orchestrator handler for report_pull_request jobs.
func (r *Reporter) Handle(ctx context.Context, job *orchestrator.Job, report func(string, any)) error {
	if r.GitHub == nil {
		return orchestrator.Permanent(errors.New("this worker has no GitHub App configuration"))
	}
	rep, err := r.Store.GetPullRequestReport(ctx, job.VersionID)
	if err != nil {
		return orchestrator.Permanent(fmt.Errorf("pull request report: %w", err))
	}
	v, err := r.Store.GetVersion(ctx, job.OrgID, job.VersionID)
	if err != nil {
		return orchestrator.Permanent(err)
	}
	repo, err := r.Store.GetRepository(ctx, job.OrgID, job.RepositoryID)
	if err != nil {
		return orchestrator.Permanent(err)
	}
	report("collecting", map[string]any{})
	in, err := r.collect(ctx, job.OrgID, repo, v)
	if err != nil {
		return err
	}
	out := Render(in)
	report("posting", map[string]any{})
	if err := r.post(ctx, &rep, out, job.VersionID, repo.ID); err != nil {
		rep.Status, rep.Error = "failed", truncateText(err.Error(), 500)
		_ = r.Store.UpdatePullRequestReport(ctx, rep)
		return err
	}
	rep.Status, rep.Error = "posted", ""
	return r.Store.UpdatePullRequestReport(ctx, rep)
}

func (r *Reporter) collect(ctx context.Context, orgID string, repo store.Repository, v store.Version) (Input, error) {
	in := Input{RepoName: repo.Name, QualityURL: r.url("/repositories/" + repo.ID + "/quality?version=" + v.ID),
		ImpactURL: r.url("/repositories/" + repo.ID + "/impact?version=" + v.ID)}
	if v.BaselineVersionID != nil {
		in.HasBaseline = true
	}
	var trigger store.Trigger
	_ = jsonUnmarshal(v.Trigger, &trigger)
	if trigger.PullRequest != nil {
		in.BaseRef = trigger.PullRequest.BaseRef
	}
	if v.Status != "ready" {
		in.AnalysisError = v.Error
		if in.AnalysisError == "" {
			in.AnalysisError = "the analysis ended with status " + v.Status
		}
		return in, nil
	}
	sum, err := QualitySummary(ctx, r.Store, orgID, v, r.Catalog())
	if err != nil {
		return in, err
	}
	in.Summary = sum
	in.HasBaseline = sum.BaselineVersionID != nil
	if in.HasBaseline {
		rows, total, err := r.Store.ListFindings(ctx, orgID, v.ID, store.FindingFilter{NewOnly: true, Status: "open", Limit: 200})
		if err != nil {
			return in, err
		}
		in.NewFindings, in.NewTotal = rows, total
		changes, _, err := r.Comparer.Compare(ctx, orgID, *sum.BaselineVersionID, v.ID)
		if err != nil {
			return in, err
		}
		if len(changes) > 0 {
			a := &impact.Analyzer{Graph: r.Graph, Scope: graph.Scope{OrganizationID: orgID, VersionID: v.ID}}
			changed, unmatched, err := a.SymbolsForChanges(ctx, changes)
			if err == nil {
				res, err := a.Analyze(ctx, changed, unmatched, impact.Options{})
				if err == nil {
					in.Impact = res
				}
			}
			if err != nil {
				in.ImpactNote = "Change impact could not be computed: " + err.Error()
			}
		}
	}
	return in, nil
}

func (r *Reporter) post(ctx context.Context, rep *store.PullRequestReport, out Rendered, versionID, repoID string) error {
	now := time.Now()
	run := githubapp.CheckRun{
		Status: "completed", Conclusion: out.Conclusion, CompletedAt: &now, ExternalID: versionID,
		DetailsURL: r.url("/repositories/" + repoID + "/quality?version=" + versionID),
		Output:     &githubapp.Output{Title: out.Title, Summary: clipMarkdown(out.Summary, 60000), Text: clipMarkdown(out.Text, 60000), Annotations: out.Annotations},
	}
	if rep.CheckRunID == nil {
		run.Name, run.HeadSHA = "USIE", rep.HeadSHA
		id, err := r.GitHub.CreateCheckRun(ctx, rep.InstallationID, rep.RepoFullName, run)
		if err != nil {
			return err
		}
		rep.CheckRunID = &id
	} else if err := r.GitHub.UpdateCheckRun(ctx, rep.InstallationID, rep.RepoFullName, *rep.CheckRunID, run); err != nil {
		return err
	}
	// Save the check run before the comment, so a retry does not create a
	// second one.
	if err := r.Store.UpdatePullRequestReport(ctx, *rep); err != nil {
		return err
	}
	if out.Comment == "" {
		return nil
	}
	existing := rep.CommentID
	if existing == nil {
		prev, err := r.Store.PreviousCommentID(ctx, rep.RepositoryID, rep.PRNumber)
		if err != nil {
			return err
		}
		existing = prev
	}
	id, err := r.GitHub.UpsertComment(ctx, rep.InstallationID, rep.RepoFullName, rep.PRNumber, existing, out.Comment)
	if err != nil {
		return err
	}
	rep.CommentID = &id
	return nil
}

var levelOf = map[string]string{"blocker": "failure", "critical": "failure", "major": "warning", "minor": "notice", "info": "notice"}

var plurals = map[string][2]string{
	"bug": {"bug", "bugs"}, "vulnerability": {"vulnerability", "vulnerabilities"},
	"hotspot": {"security hotspot", "security hotspots"}, "smell": {"code smell", "code smells"},
}

func count(n int, category string) string {
	p := plurals[category]
	if n == 1 {
		return "1 " + p[0]
	}
	return fmt.Sprintf("%d %s", n, p[1])
}

// Render turns an Input into the check run output and the comment. It is
// pure, so the wording is tested directly.
func Render(in Input) Rendered {
	var out Rendered
	if in.AnalysisError != "" {
		out.Conclusion = "neutral"
		out.Title = "Analysis failed"
		out.Summary = "USIE could not analyze this commit: " + in.AnalysisError + "\n\nThe quality gate was not evaluated."
		return out
	}
	if !in.Summary.Available {
		out.Conclusion = "neutral"
		out.Title = "No quality results"
		out.Summary = in.Summary.Reason
		return out
	}
	gate := in.Summary.Gate
	failed := []string{}
	for _, c := range gate.Conditions {
		if c.Status == "failed" {
			failed = append(failed, fmt.Sprintf("%s is %g (must be ≤ %g)", metricName(c.Metric), *c.Actual, c.Threshold))
		}
	}
	if gate.Status == "failed" {
		out.Conclusion = "failure"
		out.Title = "Quality gate failed: " + strings.Join(failed, "; ")
	} else {
		out.Conclusion = "success"
		out.Title = "Quality gate passed"
	}
	if len(out.Title) > 240 {
		out.Title = out.Title[:240] + "…"
	}

	var b strings.Builder
	if gate.Status == "failed" {
		fmt.Fprintf(&b, "**Quality gate failed.**\n\n")
	} else {
		fmt.Fprintf(&b, "**Quality gate passed.**\n\n")
	}
	if in.HasBaseline {
		base := in.BaseRef
		if base == "" {
			base = "the base branch"
		}
		fmt.Fprintf(&b, "Compared with the latest analysis of `%s`.\n\n", base)
	} else {
		fmt.Fprintf(&b, "There is no analysis of the base branch yet, so findings are not split into new and existing; conditions on new findings were not evaluated. Turn on analysis on push for the base branch to compare pull requests with it.\n\n")
	}
	b.WriteString("| Condition | Value | Result |\n|---|---|---|\n")
	for _, c := range gate.Conditions {
		val := "—"
		if c.Actual != nil {
			val = fmt.Sprintf("%g", *c.Actual)
		}
		result := map[string]string{"passed": "passed", "failed": "**failed**", "no_baseline": "no baseline"}[c.Status]
		fmt.Fprintf(&b, "| %s ≤ %g | %s | %s |\n", metricName(c.Metric), c.Threshold, val, result)
	}
	if in.HasBaseline {
		parts := []string{}
		for _, cat := range quality.Categories {
			if n := in.Summary.Categories[cat].New; n > 0 {
				parts = append(parts, count(n, cat))
			}
		}
		if len(parts) == 0 {
			b.WriteString("\nNo new findings.\n")
		} else {
			fmt.Fprintf(&b, "\n**New in this pull request:** %s.\n", strings.Join(parts, ", "))
		}
	}
	if in.Impact != nil {
		fmt.Fprintf(&b, "\n**Change impact:** risk %d/100 (%s); %d changed declarations, %d dependents, %d tests reach the change.\n",
			in.Impact.Risk.Score, in.Impact.Risk.Level, len(in.Impact.Changed), len(in.Impact.Affected), len(in.Impact.Tests))
	} else if in.ImpactNote != "" {
		fmt.Fprintf(&b, "\n%s\n", in.ImpactNote)
	}
	if in.QualityURL != "" {
		fmt.Fprintf(&b, "\n[Open the quality report](%s)", in.QualityURL)
		if in.ImpactURL != "" && in.Impact != nil {
			fmt.Fprintf(&b, " · [Open change impact](%s)", in.ImpactURL)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n<sub>Findings are pattern matches, one file at a time; review them before acting. The risk score ranks changes and is not a probability of failure.</sub>\n")
	out.Summary = b.String()

	// Details: every new finding (bounded), and the tests to run.
	var t strings.Builder
	if len(in.NewFindings) > 0 {
		fmt.Fprintf(&t, "### New findings (%d)\n\n", in.NewTotal)
		for _, f := range in.NewFindings {
			fmt.Fprintf(&t, "- **%s** %s `%s:%d` — %s\n", f.Severity, plurals[f.Category][0], f.Path, f.StartLine, oneLine(f.Message))
		}
		if in.NewTotal > len(in.NewFindings) {
			fmt.Fprintf(&t, "- … and %d more\n", in.NewTotal-len(in.NewFindings))
		}
	}
	if in.Impact != nil && len(in.Impact.Tests) > 0 {
		fmt.Fprintf(&t, "\n### Tests that reach the change (%d)\n\n", len(in.Impact.Tests))
		for i, tst := range in.Impact.Tests {
			if i == 30 {
				fmt.Fprintf(&t, "- … and %d more\n", len(in.Impact.Tests)-30)
				break
			}
			fmt.Fprintf(&t, "- `%s` (%s)\n", tst.Node.Key, tst.Confidence)
		}
	}
	out.Text = t.String()

	findings := append([]store.FindingRow(nil), in.NewFindings...)
	sort.SliceStable(findings, func(i, j int) bool { return severityOrder(findings[i].Severity) < severityOrder(findings[j].Severity) })
	for _, f := range findings {
		if len(out.Annotations) == githubapp.MaxAnnotations {
			break
		}
		end := f.EndLine
		if end < f.StartLine {
			end = f.StartLine
		}
		out.Annotations = append(out.Annotations, githubapp.Annotation{
			Path: f.Path, StartLine: f.StartLine, EndLine: end, Level: levelOf[f.Severity],
			Title: fmt.Sprintf("%s (%s, %s)", f.Rule, plurals[f.Category][0], f.Severity), Message: truncateText(f.Message, 2000),
		})
	}

	// The comment repeats the summary with the first findings and tests.
	var c strings.Builder
	c.WriteString(CommentMarker + "\n")
	fmt.Fprintf(&c, "## USIE: %s\n\n", out.Title)
	c.WriteString(out.Summary)
	if len(in.NewFindings) > 0 {
		c.WriteString("\n<details><summary>New findings</summary>\n\n")
		for i, f := range in.NewFindings {
			if i == 15 {
				fmt.Fprintf(&c, "- … and %d more in the check run\n", in.NewTotal-15)
				break
			}
			fmt.Fprintf(&c, "- **%s** `%s:%d` %s\n", f.Severity, f.Path, f.StartLine, oneLine(f.Message))
		}
		c.WriteString("\n</details>\n")
	}
	if in.Impact != nil && len(in.Impact.Tests) > 0 {
		c.WriteString("\n<details><summary>Tests to run for this change</summary>\n\n")
		for i, tst := range in.Impact.Tests {
			if i == 15 {
				fmt.Fprintf(&c, "- … and %d more\n", len(in.Impact.Tests)-15)
				break
			}
			fmt.Fprintf(&c, "- `%s`\n", tst.Node.Key)
		}
		c.WriteString("\n</details>\n")
	}
	out.Comment = clipMarkdown(c.String(), 60000)
	return out
}

func severityOrder(s string) int {
	for i, v := range quality.Severities {
		if v == s {
			return i
		}
	}
	return len(quality.Severities)
}

func metricName(m string) string {
	for _, x := range quality.Metrics {
		if x.Metric == m {
			return x.Description
		}
	}
	return m
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return truncateText(strings.ReplaceAll(s, "|", "\\|"), 300)
}

func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n] + "…"
}

func clipMarkdown(s string, n int) string { return truncateText(s, n) }
