package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	quality "github.com/ammarkarimi/usie/services/code-quality"
	ingestion "github.com/ammarkarimi/usie/services/repository-ingestion"
	analysis "github.com/ammarkarimi/usie/services/semantic-analysis"
)

// FileChecker runs the per-file quality rules (the engine's syntax-tree
// rules and the secret rules) on one file's content, outside an analysis.
// It is used to re-check a file after a proposed change. Cross-file rules
// (duplication) and the dependency check are not included.
type FileChecker struct {
	Engine  analysis.Engine
	Info    analysis.Info
	WorkDir string
}

// Findings returns the classified findings of one file's content.
func (c FileChecker) Findings(ctx context.Context, path string, content []byte) ([]quality.Finding, error) {
	rules := quality.Index(RuleCatalog(c.Info))
	category := ingestion.Categorize(path, ingestion.DetectLanguage(path))
	var raws []quality.Raw
	if lang := ingestion.ParserLanguage(path); lang != "" && c.Engine.Bin != "" {
		if err := os.MkdirAll(c.WorkDir, 0o700); err != nil {
			return nil, err
		}
		dir, err := os.MkdirTemp(c.WorkDir, "recheck-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		if err := os.WriteFile(filepath.Join(dir, "file"), content, 0o600); err != nil {
			return nil, err
		}
		var parseErr error
		err = c.Engine.Parse(ctx, dir, []analysis.ParseRequest{{ID: "0", Path: path, Language: lang, Source: "file"}}, func(r analysis.ParseResult) error {
			if r.Status != "ok" {
				parseErr = &recheckError{r.Code + ": " + r.Message}
				return nil
			}
			var ir analysis.IRSummary
			if err := json.Unmarshal(r.IR, &ir); err != nil {
				return err
			}
			for _, f := range ir.Findings {
				raws = append(raws, quality.Raw{Rule: f.Rule, StartLine: f.Span.StartLine, StartCol: f.Span.StartCol,
					EndLine: f.Span.EndLine, EndCol: f.Span.EndCol, Message: f.Message, Function: f.Function, Context: f.Context})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if parseErr != nil {
			return nil, parseErr
		}
	}
	raws = append(raws, quality.ScanSecrets(path, category, content)...)
	return quality.Assemble(path, category == ingestion.CategoryTest, raws, rules), nil
}

type recheckError struct{ msg string }

func (e *recheckError) Error() string { return "the engine could not parse the file: " + e.msg }
