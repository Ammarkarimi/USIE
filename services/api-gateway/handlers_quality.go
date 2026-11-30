package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/ammarkarimi/usie/internal/pipeline"
	"github.com/ammarkarimi/usie/internal/report"
	"github.com/ammarkarimi/usie/internal/store"
	impact "github.com/ammarkarimi/usie/services/change-impact"
	quality "github.com/ammarkarimi/usie/services/code-quality"
	graph "github.com/ammarkarimi/usie/services/knowledge-graph"
	analysis "github.com/ammarkarimi/usie/services/semantic-analysis"
	transform "github.com/ammarkarimi/usie/services/transformation"
)

var fingerprintPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// catalog is the rule catalog this API process knows. Without the engine
// binary only the text rules are described; stored findings keep their
// category and severity either way.
func (s *Server) catalog() []quality.Rule {
	info := analysis.Info{}
	if s.Engine != nil {
		info = *s.Engine
	}
	return pipeline.RuleCatalog(info)
}

func (s *Server) listRules(w http.ResponseWriter, r *http.Request, _ *store.Principal) error {
	writeJSON(w, http.StatusOK, map[string]any{
		"rules":                  s.catalog(),
		"metrics":                quality.Metrics,
		"engine_rules_available": s.Engine != nil,
	})
	return nil
}

func (s *Server) gateFor(r *http.Request, orgID, repoID string) ([]quality.Condition, bool, error) {
	return report.GateConditions(r.Context(), s.Store, orgID, repoID)
}

func (s *Server) versionQuality(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	v, _, err := s.readyVersion(r, p)
	if err != nil {
		return err
	}
	sum, err := report.QualitySummary(r.Context(), s.Store, p.OrgID, v, s.catalog())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, sum)
	return nil
}

var findingStatuses = map[string]bool{"open": true, "reviewed": true, "accepted": true, "false_positive": true, "safe": true, "all": true}

func oneOf(values []string, v string) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Server) listFindings(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	v, _, err := s.readyVersion(r, p)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := store.FindingFilter{
		Category: q.Get("category"), Severity: q.Get("severity"), Rule: q.Get("rule"), Status: q.Get("status"),
		NewOnly: q.Get("new") == "true",
	}
	if f.Category != "" && !oneOf(quality.Categories, f.Category) {
		return errBadRequest("unknown category %q", f.Category)
	}
	if f.Severity != "" && !oneOf(quality.Severities, f.Severity) {
		return errBadRequest("unknown severity %q", f.Severity)
	}
	if f.Status != "" && !findingStatuses[f.Status] {
		return errBadRequest("unknown status %q", f.Status)
	}
	if len(f.Rule) > 100 {
		return errBadRequest("rule is too long")
	}
	if raw := q.Get("path"); raw != "" {
		dir := strings.HasSuffix(raw, "/")
		clean, err := repoPath(strings.TrimSuffix(raw, "/"), false)
		if err != nil {
			return err
		}
		if dir {
			clean += "/"
		}
		f.Path = clean
	}
	if f.Limit, err = queryInt(r, "limit", 50, 1, 500); err != nil {
		return err
	}
	if f.Offset, err = queryInt(r, "offset", 0, 0, 1_000_000); err != nil {
		return err
	}
	rows, total, err := s.Store.ListFindings(r.Context(), p.OrgID, v.ID, f)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": rows, "total": total})
	return nil
}

func (s *Server) findingTarget(r *http.Request, p *store.Principal) (repoID, fingerprint, category string, err error) {
	if repoID, err = pathID(r, "id"); err != nil {
		return
	}
	fingerprint = r.PathValue("fingerprint")
	if !fingerprintPattern.MatchString(fingerprint) {
		err = errBadRequest("invalid finding fingerprint")
		return
	}
	category, err = s.Store.FindingCategory(r.Context(), p.OrgID, repoID, fingerprint)
	return
}

func (s *Server) reviewFinding(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	repoID, fp, category, err := s.findingTarget(r, p)
	if err != nil {
		return err
	}
	var body struct {
		Status  string `json:"status"`
		Comment string `json:"comment"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	body.Comment = strings.TrimSpace(body.Comment)
	switch {
	case category == "hotspot" && body.Status != "safe" && body.Status != "accepted":
		return errBadRequest("a security hotspot is reviewed as safe or accepted")
	case category != "hotspot" && body.Status != "accepted" && body.Status != "false_positive":
		return errBadRequest("a finding is reviewed as accepted or false_positive")
	case len(body.Comment) > 2000:
		return errBadRequest("comment is longer than 2000 characters")
	case body.Status == "false_positive" && body.Comment == "":
		return errBadRequest("explain in a comment why this is a false positive")
	}
	if err := s.Store.ReviewFinding(r.Context(), p.OrgID, repoID, fp, body.Status, body.Comment, p.UserID); err != nil {
		return err
	}
	s.audit(r, p, "finding.reviewed", "finding", fp, "success", map[string]any{"repository_id": repoID, "status": body.Status})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) reopenFinding(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	repoID, fp, _, err := s.findingTarget(r, p)
	if err != nil {
		return err
	}
	existed, err := s.Store.ReopenFinding(r.Context(), p.OrgID, repoID, fp)
	if err != nil {
		return err
	}
	if existed {
		s.audit(r, p, "finding.reopened", "finding", fp, "success", map[string]any{"repository_id": repoID})
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) getQualityGate(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	repoID, err := pathID(r, "id")
	if err != nil {
		return err
	}
	conds, isDefault, err := s.gateFor(r, p.OrgID, repoID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"conditions": conds, "default": isDefault, "metrics": quality.Metrics})
	return nil
}

func (s *Server) setQualityGate(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	repoID, err := pathID(r, "id")
	if err != nil {
		return err
	}
	var body struct {
		Conditions []quality.Condition `json:"conditions"`
		Default    bool                `json:"default"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	var raw json.RawMessage
	if !body.Default {
		if body.Conditions == nil {
			return errBadRequest("send conditions, or default: true to use the default gate")
		}
		if err := quality.ValidateGate(body.Conditions); err != nil {
			return errBadRequest("%s", err.Error())
		}
		if raw, err = json.Marshal(body.Conditions); err != nil {
			return err
		}
	}
	if err := s.Store.SetQualityGate(r.Context(), p.OrgID, repoID, raw); err != nil {
		return err
	}
	s.audit(r, p, "quality_gate.updated", "repository", repoID, "success", map[string]any{"default": body.Default, "conditions": len(body.Conditions)})
	return s.getQualityGate(w, r, p)
}

// fixFinding asks the AI for a change that fixes one finding. The request
// text is built on the server from the stored finding and the rule.
func (s *Server) fixFinding(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	if err := s.requireChanges(); err != nil {
		return err
	}
	repoID, err := pathID(r, "id")
	if err != nil {
		return err
	}
	fp := r.PathValue("fingerprint")
	if !fingerprintPattern.MatchString(fp) {
		return errBadRequest("invalid finding fingerprint")
	}
	var body struct {
		VersionID string `json:"version_id"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if !store.ValidID(body.VersionID) {
		return errBadRequest("version_id must be a version id")
	}
	v, err := s.Store.GetVersion(r.Context(), p.OrgID, strings.ToLower(body.VersionID))
	if err != nil {
		return err
	}
	if v.RepositoryID != repoID {
		return store.ErrNotFound
	}
	f, err := s.Store.GetFinding(r.Context(), p.OrgID, v.ID, fp)
	if err != nil {
		return err
	}
	rule := quality.Index(s.catalog())[f.Rule]
	ref := transform.FindingRef{
		Fingerprint: f.Fingerprint, Rule: f.Rule, RuleName: rule.Name, Category: f.Category, Severity: f.Severity,
		Path: f.Path, StartLine: f.StartLine, EndLine: f.EndLine, Function: f.Function, Message: f.Message,
	}
	// Focus on the innermost declaration around the finding, else its file.
	focus := "file:" + f.Path
	a := &impact.Analyzer{Graph: s.Graph, Scope: graph.Scope{OrganizationID: p.OrgID, VersionID: v.ID}}
	if changed, _, err := a.SymbolsForChanges(r.Context(), []impact.FileChange{{Path: f.Path, Status: "modified",
		Ranges: []impact.LineRange{{Start: f.StartLine, End: max(f.StartLine, f.EndLine)}}}}); err == nil && len(changed) > 0 {
		focus = changed[0].Node.Key
	}
	c, err := s.Changes.Propose(r.Context(), transform.ProposeInput{OrgID: p.OrgID, UserID: p.UserID, VersionID: v.ID,
		Request: transform.FixRequest(ref, rule), FocusKey: focus, Finding: &ref})
	if err != nil {
		return s.changeError(err)
	}
	s.audit(r, p, "change.propose", "code_change", c.ID, "success", map[string]any{"version_id": v.ID, "finding": fp, "rule": f.Rule})
	writeJSON(w, http.StatusAccepted, c)
	return nil
}
