package ingestion

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

// LockedPackage is an exact package version recorded in a lockfile,
// including transitive dependencies. Lockfiles are read as data; package
// managers are never run.
type LockedPackage struct {
	ManifestPath string `json:"manifest_path"`
	Ecosystem    string `json:"ecosystem"`
	Name         string `json:"name"`
	Version      string `json:"version"`
}

// maxLockedPackages bounds what one repository's lockfiles contribute.
const maxLockedPackages = 50_000

func isLockfile(base string) bool {
	switch base {
	case "package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "cargo.lock", "poetry.lock",
		"pipfile.lock", "packages.lock.json":
		return true
	}
	return false
}

func (c *ManifestCollector) lock(p, ecosystem, name, version string) {
	name, version = strings.TrimSpace(name), strings.TrimSpace(version)
	if name == "" || version == "" || len(name) > 214 || len(version) > 100 || len(c.facts.Locked) >= maxLockedPackages {
		return
	}
	key := LockedPackage{ManifestPath: p, Ecosystem: ecosystem, Name: name, Version: version}
	if c.locked == nil {
		c.locked = map[LockedPackage]bool{}
	}
	if c.locked[key] {
		return
	}
	c.locked[key] = true
	c.facts.Locked = append(c.facts.Locked, key)
}

func (c *ManifestCollector) lockfile(p string, content []byte) {
	switch strings.ToLower(path.Base(p)) {
	case "package-lock.json", "npm-shrinkwrap.json":
		c.npmLock(p, content)
	case "yarn.lock":
		c.yarnLock(p, content)
	case "pnpm-lock.yaml":
		c.pnpmLock(p, content)
	case "cargo.lock", "poetry.lock":
		c.tomlLock(p, content)
	case "pipfile.lock":
		c.pipfileLock(p, content)
	case "packages.lock.json":
		c.nugetLock(p, content)
	}
}

func (c *ManifestCollector) npmLock(p string, content []byte) {
	var doc struct {
		Packages map[string]struct {
			Version string `json:"version"`
			Link    bool   `json:"link"`
		} `json:"packages"`
		Dependencies map[string]npmLockV1 `json:"dependencies"`
	}
	if err := json.Unmarshal(content, &doc); err != nil {
		c.problem(p, err)
		return
	}
	if len(doc.Packages) > 0 {
		for key, pkg := range doc.Packages {
			i := strings.LastIndex(key, "node_modules/")
			if i < 0 || pkg.Link || !registryVersion(pkg.Version) {
				continue // the root package, workspace links, git or file sources
			}
			c.lock(p, "npm", key[i+len("node_modules/"):], pkg.Version)
		}
		return
	}
	var walk func(map[string]npmLockV1, int)
	walk = func(deps map[string]npmLockV1, depth int) {
		if depth > 64 {
			return
		}
		for name, d := range deps {
			if registryVersion(d.Version) {
				c.lock(p, "npm", name, d.Version)
			}
			walk(d.Dependencies, depth+1)
		}
	}
	walk(doc.Dependencies, 0)
}

type npmLockV1 struct {
	Version      string               `json:"version"`
	Dependencies map[string]npmLockV1 `json:"dependencies"`
}

// registryVersion excludes git, file, link and URL sources.
func registryVersion(v string) bool {
	return v != "" && !strings.Contains(v, ":") && !strings.Contains(v, "/")
}

// yarnLock reads classic (v1) and Berry lockfiles:
//
//	"lodash@^4.17.15", lodash@^4.17.20:       lodash@npm:^4.17.15:
//	  version "4.17.21"                         version: 4.17.21
func (c *ManifestCollector) yarnLock(p string, content []byte) {
	var names []string
	for _, line := range strings.Split(string(content), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line[0] != ' ' && strings.HasSuffix(strings.TrimSpace(line), ":") {
			names = names[:0]
			for _, spec := range strings.Split(strings.TrimSuffix(strings.TrimSpace(line), ":"), ",") {
				spec = strings.Trim(strings.TrimSpace(spec), `"`)
				if i := strings.LastIndex(spec, "@"); i > 0 {
					rng := spec[i+1:]
					if strings.HasPrefix(rng, "npm:") || !strings.Contains(rng, ":") {
						names = append(names, spec[:i])
					}
				}
			}
			continue
		}
		t := strings.TrimSpace(line)
		var v string
		switch {
		case strings.HasPrefix(t, "version: "):
			v = strings.TrimPrefix(t, "version: ")
		case strings.HasPrefix(t, "version "):
			v = strings.TrimPrefix(t, "version ")
		default:
			continue
		}
		v = strings.Trim(v, `"`)
		if len(names) > 0 && registryVersion(v) {
			c.lock(p, "npm", names[0], v)
		}
		names = names[:0]
	}
}

func (c *ManifestCollector) pnpmLock(p string, content []byte) {
	var doc struct {
		Packages map[string]any `yaml:"packages"`
	}
	if err := yaml.Unmarshal(content, &doc); err != nil {
		c.problem(p, err)
		return
	}
	for key := range doc.Packages {
		// "/lodash@4.17.21", "lodash@4.17.21", "/@babel/core@7.0.0(supports-color@8)"
		k := strings.TrimPrefix(key, "/")
		if i := strings.Index(k, "("); i >= 0 {
			k = k[:i]
		}
		i := strings.LastIndex(k, "@")
		if i <= 0 {
			continue
		}
		if v := k[i+1:]; registryVersion(v) {
			c.lock(p, "npm", k[:i], v)
		}
	}
}

func (c *ManifestCollector) tomlLock(p string, content []byte) {
	var doc struct {
		Package []struct {
			Name    string `toml:"name"`
			Version string `toml:"version"`
			// Cargo: registry source; absent for workspace crates.
			Source any `toml:"source"`
		} `toml:"package"`
	}
	if err := toml.Unmarshal(content, &doc); err != nil {
		c.problem(p, err)
		return
	}
	cargo := strings.EqualFold(path.Base(p), "cargo.lock")
	for _, pkg := range doc.Package {
		switch src := pkg.Source.(type) {
		case string:
			if cargo && !strings.HasPrefix(src, "registry+") && !strings.HasPrefix(src, "sparse+") {
				continue // git dependency
			}
		case map[string]any:
			if t, _ := src["type"].(string); t != "" && t != "legacy" {
				continue // poetry: git, directory, file or url source
			}
		case nil:
			if cargo {
				continue // a crate of this workspace
			}
		}
		if cargo {
			c.lock(p, "cargo", pkg.Name, pkg.Version)
		} else {
			c.lock(p, "pypi", pkg.Name, pkg.Version)
		}
	}
}

func (c *ManifestCollector) pipfileLock(p string, content []byte) {
	var doc map[string]map[string]struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(content, &doc); err != nil {
		c.problem(p, err)
		return
	}
	for _, section := range []string{"default", "develop"} {
		for name, pkg := range doc[section] {
			if v, ok := strings.CutPrefix(pkg.Version, "=="); ok {
				c.lock(p, "pypi", name, v)
			}
		}
	}
}

func (c *ManifestCollector) nugetLock(p string, content []byte) {
	var doc struct {
		Dependencies map[string]map[string]struct {
			Type     string `json:"type"`
			Resolved string `json:"resolved"`
		} `json:"dependencies"`
	}
	if err := json.Unmarshal(content, &doc); err != nil {
		c.problem(p, err)
		return
	}
	for _, framework := range doc.Dependencies {
		for name, pkg := range framework {
			if pkg.Type != "Project" {
				c.lock(p, "nuget", name, pkg.Resolved)
			}
		}
	}
}
