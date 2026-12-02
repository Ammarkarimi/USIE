// Command callgraph runs USIE's engine on each case of the PyCG
// micro-benchmark and writes, per case, the call edges of USIE's knowledge
// graph in the benchmark's naming scheme, with their confidence.
//
//	go run ./evaluation/pycg/callgraph -engine BIN -snippets DIR -out FILE
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	analysis "github.com/ammarkarimi/usie/services/semantic-analysis"
)

// Edge is one call edge: caller, callee, confidence.
type Edge [3]string

type caseResult struct {
	Status  string  `json:"status"`
	Error   string  `json:"error,omitempty"`
	Seconds float64 `json:"seconds"`
	Edges   []Edge  `json:"edges"`
	// Callees USIE could not name in the benchmark's scheme (external code).
	External int `json:"external"`
}

func main() {
	bin := flag.String("engine", "", "usie-engine binary")
	snippets := flag.String("snippets", "", "micro-benchmark snippets directory")
	out := flag.String("out", "", "output JSON file")
	flag.Parse()
	engine := analysis.Engine{Bin: *bin, ParseTimeout: 10 * time.Second, MaxFileBytes: 2 << 20}
	results := map[string]caseResult{}
	var cases []string
	_ = filepath.WalkDir(*snippets, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "callgraph.json" {
			cases = append(cases, filepath.Dir(p))
		}
		return nil
	})
	sort.Strings(cases)
	for _, dir := range cases {
		rel, _ := filepath.Rel(*snippets, dir)
		start := time.Now()
		r, err := analyse(engine, dir)
		if err != nil {
			r = caseResult{Status: "crash", Error: err.Error()}
		} else {
			r.Status = "ok"
		}
		r.Seconds = time.Since(start).Seconds()
		results[filepath.ToSlash(rel)] = r
	}
	data, _ := json.MarshalIndent(results, "", " ")
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%d cases\n", len(results))
}

func analyse(engine analysis.Engine, dir string) (caseResult, error) {
	ctx := context.Background()
	var paths []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".py") {
			rel, _ := filepath.Rel(dir, p)
			paths = append(paths, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(paths)
	var reqs []analysis.ParseRequest
	for i, p := range paths {
		reqs = append(reqs, analysis.ParseRequest{ID: fmt.Sprint(i), Path: p, Language: "python", Source: p})
	}
	irs := map[string][]byte{}
	err := engine.Parse(ctx, dir, reqs, func(r analysis.ParseResult) error {
		if r.Status == "ok" {
			irs[r.Path] = r.IR
		}
		return nil
	})
	if err != nil {
		return caseResult{}, err
	}
	var files []analysis.ResolveFile
	for _, p := range paths {
		if ir, ok := irs[p]; ok {
			ir := ir
			files = append(files, analysis.ResolveFile{Path: p, Open: func() ([]byte, error) { return ir, nil }})
		}
	}
	res, err := engine.Resolve(ctx, analysis.ResolveConfig{Paths: paths}, files)
	if err != nil {
		return caseResult{}, err
	}
	if os.Getenv("DUMP") != "" {
		for _, n := range res.Nodes {
			fmt.Printf("node %s %s %q\n", n.Kind, n.Key, n.QualifiedName)
		}
		for _, e := range res.Edges {
			fmt.Printf("edge %s %s -> %s (%s, %s)\n", e.Kind, e.Src, e.Dst, e.Confidence, e.Rule)
		}
	}
	return convert(res), nil
}

// moduleName is the benchmark's name of a module: its path, dotted, with a
// package's __init__.py named after the package.
func moduleName(path string) string {
	m := strings.TrimSuffix(path, ".py")
	m = strings.TrimSuffix(m, "/__init__")
	return strings.ReplaceAll(m, "/", ".")
}

var rank = map[string]int{"confirmed": 0, "probable": 1, "inferred": 2}

var redefined = regexp.MustCompile(`~[0-9]+`)

// convert names USIE's CALLS and INSTANTIATES edges in the benchmark's
// scheme. A call of a class is a call of its __init__ when the program
// defines one (Python's own object.__init__ is not in the ground truths).
// Calls made in a class body are made by the scope that runs the body.
// Edges to external packages have no function name and are counted, not
// converted. Edges whose callee is not a function (a variable holding one)
// keep the variable's name: they match nothing and count as wrong.
func convert(res *analysis.Resolution) caseResult {
	kind := map[string]string{}
	for _, n := range res.Nodes {
		kind[n.Key] = n.Kind
	}
	name := func(key string) (string, bool) {
		switch {
		case strings.HasPrefix(key, "file:"):
			return moduleName(strings.TrimPrefix(key, "file:")), true
		case strings.HasPrefix(key, "sym:"):
			rest := strings.TrimPrefix(key, "sym:")
			i := strings.Index(rest, "#")
			if i < 0 {
				return "", false
			}
			// USIE numbers a name defined again (handler~2); the benchmark
			// treats every definition of a name as one node.
			return moduleName(rest[:i]) + "." + redefined.ReplaceAllString(rest[i+1:], ""), true
		}
		return "", false
	}
	// The caller of code in a class body is the scope around the class.
	caller := func(key string) (string, bool) {
		for kind[key] == "class" {
			i := strings.LastIndex(key, ".")
			if i < 0 || i < strings.Index(key, "#") {
				// A top-level class: its body runs in the module.
				return name("file:" + strings.TrimPrefix(key[:strings.Index(key, "#")], "sym:"))
			}
			key = key[:i]
		}
		return name(key)
	}
	best := map[[2]string]string{}
	external := 0
	for _, e := range res.Edges {
		if e.Kind != "CALLS" && e.Kind != "INSTANTIATES" {
			continue
		}
		dst := e.Dst
		if e.Kind == "INSTANTIATES" {
			init := dst + ".__init__"
			if _, ok := kind[init]; !ok {
				continue
			}
			dst = init
		}
		if strings.HasPrefix(dst, "ext:") {
			external++
			continue
		}
		from, ok1 := caller(e.Src)
		to, ok2 := name(dst)
		if !ok1 || !ok2 {
			continue
		}
		k := [2]string{from, to}
		if c, ok := best[k]; !ok || rank[e.Confidence] < rank[c] {
			best[k] = e.Confidence
		}
	}
	out := caseResult{External: external, Edges: []Edge{}}
	for k, c := range best {
		out.Edges = append(out.Edges, Edge{k[0], k[1], c})
	}
	sort.Slice(out.Edges, func(i, j int) bool {
		a, b := out.Edges[i], out.Edges[j]
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		return a[1] < b[1]
	})
	return out
}
