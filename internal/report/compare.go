package report

import (
	"bytes"
	"context"
	"fmt"
	"sort"

	"github.com/ammarkarimi/usie/internal/pipeline"
	"github.com/ammarkarimi/usie/internal/platform/blob"
	"github.com/ammarkarimi/usie/internal/store"
	impact "github.com/ammarkarimi/usie/services/change-impact"
)

// MaxCompareFiles bounds the modified files compared line by line.
const MaxCompareFiles = 1000

// Comparer lists what changed between two analyzed versions.
type Comparer struct {
	Store        *store.Store
	Blobs        blob.Store
	MaxFileBytes int64
}

// Compare lists the files that differ between base and head and, for
// modified text files, the head lines that changed.
func (c Comparer) Compare(ctx context.Context, orgID, baseID, headID string) ([]impact.FileChange, []string, error) {
	baseFiles, err := c.allFiles(ctx, orgID, baseID)
	if err != nil {
		return nil, nil, err
	}
	headFiles, err := c.allFiles(ctx, orgID, headID)
	if err != nil {
		return nil, nil, err
	}
	var changes []impact.FileChange
	var notes []string
	compared := 0
	for path, hf := range headFiles {
		bf, inBase := baseFiles[path]
		switch {
		case !inBase:
			changes = append(changes, impact.FileChange{Path: path, Status: "whole", Reason: "file added since the base version"})
		case bf.ContentHash == hf.ContentHash:
		default:
			compared++
			if compared > MaxCompareFiles {
				notes = append(notes, fmt.Sprintf("%s: not compared (more than %d modified files)", path, MaxCompareFiles))
				continue
			}
			ranges, ok := c.changedLines(ctx, orgID, bf, hf)
			if !ok {
				changes = append(changes, impact.FileChange{Path: path, Status: "whole", Reason: "file modified (content not comparable line by line)"})
				continue
			}
			if len(ranges) > 0 {
				changes = append(changes, impact.FileChange{Path: path, Status: "modified", Ranges: ranges})
			}
		}
	}
	for path := range baseFiles {
		if _, ok := headFiles[path]; !ok {
			notes = append(notes, fmt.Sprintf("%s: deleted since the base version; references to it that remain appear as unresolved in this version", path))
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	sort.Strings(notes)
	return changes, notes, nil
}

func (c Comparer) allFiles(ctx context.Context, orgID, versionID string) (map[string]store.SourceFile, error) {
	out := map[string]store.SourceFile{}
	const page = 5000
	for offset := 0; ; offset += page {
		files, total, err := c.Store.ListFiles(ctx, orgID, versionID, store.FileQuery{Recursive: true, Limit: page, Offset: offset})
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			out[f.Path] = f
		}
		if int64(offset+page) >= total || len(files) == 0 {
			return out, nil
		}
	}
}

func (c Comparer) changedLines(ctx context.Context, orgID string, base, head store.SourceFile) ([]impact.LineRange, bool) {
	read := func(f store.SourceFile) (string, bool) {
		if !f.ContentStored || (f.Encoding != "utf-8" && f.Encoding != "utf-8-bom") {
			return "", false
		}
		data, err := blob.GetBytes(ctx, c.Blobs, pipeline.SourceKey(orgID, f.ContentHash), c.MaxFileBytes)
		if err != nil {
			return "", false
		}
		return string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})), true
	}
	a, ok := read(base)
	if !ok {
		return nil, false
	}
	b, ok := read(head)
	if !ok {
		return nil, false
	}
	return impact.ChangedLines(a, b)
}
