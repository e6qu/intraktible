// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	// toolPattern matches a Go command named by package path and version, as in
	// `go run example.org/x/cmd/tool@v1.2.3`. The first path element must be a
	// host name, which keeps GitHub Actions (`owner/repo@sha`) and image
	// references (`name:tag@sha256:…`) out.
	toolPattern = regexp.MustCompile(`\b([a-z0-9-]+(?:\.[a-z0-9-]+)+/[A-Za-z0-9._/-]+)@(latest|v[0-9][A-Za-z0-9.+-]*)`)
	requireLine = regexp.MustCompile(`^(\S+)\s+(v\S+)(\s*//.*)?$`)
)

// parseGoMod returns every requirement of a go.mod, and the Go release it
// names. A replace directive is refused: it would make the built code differ
// from the version checked.
func parseGoMod(source, text string) ([]dep, error) {
	var deps []dep
	inRequire := false
	for n, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "" || strings.HasPrefix(line, "//"):
			continue
		case strings.HasPrefix(line, "go ") || strings.HasPrefix(line, "toolchain "):
			// The toolchain is a dependency too: with GOTOOLCHAIN=auto the go
			// command downloads this exact release as a module.
			release := strings.TrimPrefix(strings.Fields(line)[1], "go")
			deps = append(deps, dep{Ecosystem: "Go", Name: "golang.org/toolchain",
				Version: "v0.0.1-go" + release + ".linux-amd64", Source: source})
			continue
		case strings.HasPrefix(line, "replace"):
			return nil, fmt.Errorf("%s:%d: replace directives are not supported by the cooldown check", source, n+1)
		case line == "require (":
			inRequire = true
			continue
		case inRequire && line == ")":
			inRequire = false
			continue
		case strings.HasPrefix(line, "require "):
			line = strings.TrimSpace(strings.TrimPrefix(line, "require "))
		case !inRequire:
			continue
		}
		m := requireLine.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("%s:%d: cannot read requirement %q", source, n+1, line)
		}
		deps = append(deps, dep{Ecosystem: "Go", Name: m[1], Version: m[2], Source: source})
	}
	if len(deps) < 2 {
		return nil, fmt.Errorf("%s: no requirements found", source)
	}
	return deps, nil
}

// findTools returns the versioned Go tools the given files run, and the
// references that name a tool without pinning its version.
func findTools(files map[string]string) (tools []dep, unpinned []string) {
	seen := map[dep]bool{}
	for name, text := range files {
		for _, m := range toolPattern.FindAllStringSubmatch(text, -1) {
			if m[2] == "latest" {
				unpinned = append(unpinned, m[1]+"@latest ("+name+")")
				continue
			}
			d := dep{Ecosystem: "Go", Name: m[1], Version: m[2], Source: name, Tool: true}
			if !seen[d] {
				seen[d] = true
				tools = append(tools, d)
			}
		}
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].String()+tools[i].Source < tools[j].String()+tools[j].Source })
	sort.Strings(unpinned)
	return tools, unpinned
}

// parseNPMLock returns every registry package of an npm lock file (version 2
// or 3). A package fetched from anywhere but the registry has no publish time
// to check and is refused.
func parseNPMLock(source string, raw []byte) ([]dep, error) {
	var lock struct {
		LockfileVersion int `json:"lockfileVersion"`
		Packages        map[string]struct {
			Name     string `json:"name"`
			Version  string `json:"version"`
			Resolved string `json:"resolved"`
			Link     bool   `json:"link"`
			InBundle bool   `json:"inBundle"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	if lock.LockfileVersion < 2 || len(lock.Packages) == 0 {
		return nil, fmt.Errorf("%s: need a lockfileVersion 2 or 3 lock with a packages section", source)
	}
	seen := map[dep]bool{}
	var deps []dep
	for path, p := range lock.Packages {
		// The root project, workspace links, and packages shipped inside their
		// parent's tarball have no registry release of their own.
		if path == "" || p.Link || p.InBundle {
			continue
		}
		name := p.Name
		if name == "" {
			name = path[strings.LastIndex(path, "node_modules/")+len("node_modules/"):]
		}
		if !strings.HasPrefix(p.Resolved, "https://registry.npmjs.org/") {
			return nil, fmt.Errorf("%s: %s is resolved from %q, not the npm registry", source, path, p.Resolved)
		}
		d := dep{Ecosystem: "npm", Name: name, Version: p.Version, Source: source}
		if !seen[d] {
			seen[d] = true
			deps = append(deps, d)
		}
	}
	sort.Slice(deps, func(i, j int) bool { return deps[i].String() < deps[j].String() })
	return deps, nil
}

// semver is a parsed semantic version: numbers, then pre-release identifiers.
type semver struct {
	numbers [3]int
	pre     []string
}

func parseSemver(v string) (semver, bool) {
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	core, pre, hasPre := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	var out semver
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return semver{}, false
		}
		out.numbers[i] = n
	}
	if hasPre {
		if pre == "" {
			return semver{}, false
		}
		out.pre = strings.Split(pre, ".")
	}
	return out, true
}

// compareSemver orders two versions by semantic-version precedence.
func compareSemver(a, b semver) int {
	for i := range a.numbers {
		if a.numbers[i] != b.numbers[i] {
			return a.numbers[i] - b.numbers[i]
		}
	}
	switch {
	case len(a.pre) == 0 && len(b.pre) == 0:
		return 0
	case len(a.pre) == 0:
		return 1
	case len(b.pre) == 0:
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		if c := compareIdentifier(a.pre[i], b.pre[i]); c != 0 {
			return c
		}
	}
	return len(a.pre) - len(b.pre)
}

func compareIdentifier(a, b string) int {
	an, aErr := strconv.Atoi(a)
	bn, bErr := strconv.Atoi(b)
	switch {
	case aErr == nil && bErr == nil:
		return an - bn
	case aErr == nil:
		return -1
	case bErr == nil:
		return 1
	}
	return strings.Compare(a, b)
}
