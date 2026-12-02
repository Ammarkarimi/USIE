package pipeline

import (
	"bytes"
	"context"
	"io"
	"strings"

	quality "github.com/ammarkarimi/usie/services/code-quality"
	orchestrator "github.com/ammarkarimi/usie/services/execution-orchestrator"
	ingestion "github.com/ammarkarimi/usie/services/repository-ingestion"
	"github.com/ammarkarimi/usie/services/scanner"
)

// dependencyStats is stored with the version's quality stats.
type dependencyStats = scanner.DependencyStats

type dependencyCheck struct {
	matches map[string][]quality.Raw // by manifest path
	stats   dependencyStats
}

// checkDependencies looks up exact dependency versions in the
// vulnerability database. It never fails the analysis: an unavailable
// database is recorded in the stats instead.
func (p *Pipeline) checkDependencies(ctx context.Context, job *orchestrator.Job, facts ingestion.ManifestFacts, files []*fileState) dependencyCheck {
	byPath := map[string]*fileState{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	matches, stats := scanner.MatchDependencies(ctx, p.Vulns, facts, func(manifest string) []string {
		return p.manifestLines(ctx, job.OrgID, byPath[manifest])
	})
	if stats.Error != "" {
		p.Log.Warn("dependency vulnerability check failed", "job_id", job.ID, "error", stats.Error)
	}
	return dependencyCheck{matches: matches, stats: stats}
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
