// SPDX-License-Identifier: AGPL-3.0-or-later

// Command npmlicenses fails when a package in the npm lock file is not under a
// license the project may combine with AGPL-3.0-or-later (docs/LICENSING.md).
//
// It reads the SPDX expression the lock file records for every installed
// package, development tools included: `A OR B` passes when either side is
// allowed, `A AND B` only when both are, and `A WITH exception` when A is. A
// package with no license, or one the check cannot read, fails. The expression
// is what the package declares about itself; the check does not read license
// texts.
//
// Run it with `make licenses`.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// pkg is one installed package and the license it declares.
type pkg struct {
	Name    string
	Version string
	License string
	Dev     bool
}

// parseLock returns every package an npm lock file (version 2 or 3) installs.
func parseLock(source string, raw []byte) ([]pkg, error) {
	var lock struct {
		LockfileVersion int `json:"lockfileVersion"`
		Packages        map[string]struct {
			Version string          `json:"version"`
			License json.RawMessage `json:"license"`
			Link    bool            `json:"link"`
			Dev     bool            `json:"dev"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	if lock.LockfileVersion < 2 || len(lock.Packages) == 0 {
		return nil, fmt.Errorf("%s: need a lockfileVersion 2 or 3 lock with a packages section", source)
	}
	var out []pkg
	for path, p := range lock.Packages {
		// "" is the project itself; a link points at a workspace of the project.
		if path == "" || p.Link {
			continue
		}
		name := path[strings.LastIndex(path, "node_modules/")+len("node_modules/"):]
		license := ""
		if len(p.License) > 0 {
			// Anything but a string (the long-deprecated object and array forms)
			// is left empty and reported as unreadable.
			_ = json.Unmarshal(p.License, &license)
		}
		out = append(out, pkg{Name: name, Version: p.Version, License: license, Dev: p.Dev})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name+"@"+out[i].Version < out[j].Name+"@"+out[j].Version
	})
	return out, nil
}

// expression evaluates an SPDX license expression against an allowlist.
type expression struct {
	tokens  []string
	pos     int
	allowed map[string]bool
}

func tokenize(s string) []string {
	s = strings.NewReplacer("(", " ( ", ")", " ) ").Replace(s)
	return strings.Fields(s)
}

func (e *expression) peek() string {
	if e.pos < len(e.tokens) {
		return e.tokens[e.pos]
	}
	return ""
}

// or parses `and (OR and)*`.
func (e *expression) or() (bool, error) {
	ok, err := e.and()
	if err != nil {
		return false, err
	}
	for e.peek() == "OR" {
		e.pos++
		right, err := e.and()
		if err != nil {
			return false, err
		}
		ok = ok || right
	}
	return ok, nil
}

// and parses `term (AND term)*`.
func (e *expression) and() (bool, error) {
	ok, err := e.term()
	if err != nil {
		return false, err
	}
	for e.peek() == "AND" {
		e.pos++
		right, err := e.term()
		if err != nil {
			return false, err
		}
		ok = ok && right
	}
	return ok, nil
}

// term parses a parenthesised expression, or `license (WITH exception)?`.
func (e *expression) term() (bool, error) {
	token := e.peek()
	switch token {
	case "", ")", "AND", "OR", "WITH":
		return false, fmt.Errorf("expected a license, found %q", token)
	case "(":
		e.pos++
		ok, err := e.or()
		if err != nil {
			return false, err
		}
		if e.peek() != ")" {
			return false, errors.New("missing closing parenthesis")
		}
		e.pos++
		return ok, nil
	}
	e.pos++
	if e.peek() == "WITH" {
		// An exception only adds permissions to the license it modifies.
		e.pos += 2
		if e.pos > len(e.tokens) {
			return false, errors.New("WITH names no exception")
		}
	}
	return e.allowed[token], nil
}

// permitted reports whether an SPDX expression can be satisfied using only
// allowed licenses.
func permitted(license string, allowed map[string]bool) (bool, error) {
	e := &expression{tokens: tokenize(license), allowed: allowed}
	if len(e.tokens) == 0 {
		return false, errors.New("no license recorded")
	}
	ok, err := e.or()
	if err != nil {
		return false, err
	}
	if e.pos != len(e.tokens) {
		return false, fmt.Errorf("unexpected %q", e.peek())
	}
	return ok, nil
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("npmlicenses", flag.ContinueOnError)
	fs.SetOutput(stderr)
	lockPath := fs.String("lock", "web/package-lock.json", "the npm lock file to check")
	allow := fs.String("allowed", "", "comma-separated SPDX identifiers a package may be licensed under")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	allowed := map[string]bool{}
	for _, id := range strings.Split(*allow, ",") {
		if id = strings.TrimSpace(id); id != "" {
			allowed[id] = true
		}
	}
	if len(allowed) == 0 {
		_, _ = fmt.Fprintln(stderr, "npmlicenses: -allowed is empty; nothing could pass")
		return 2
	}
	raw, err := os.ReadFile(*lockPath)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "npmlicenses:", err)
		return 1
	}
	pkgs, err := parseLock(*lockPath, raw)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "npmlicenses:", err)
		return 1
	}
	failed := 0
	for _, p := range pkgs {
		scope := "shipped"
		if p.Dev {
			scope = "dev-only"
		}
		ok, err := permitted(p.License, allowed)
		switch {
		case err != nil:
			_, _ = fmt.Fprintf(stdout, "UNREADABLE  %s@%s (%s): license %q: %v\n", p.Name, p.Version, scope, p.License, err)
			failed++
		case !ok:
			_, _ = fmt.Fprintf(stdout, "DISALLOWED  %s@%s (%s): %s\n", p.Name, p.Version, scope, p.License)
			failed++
		}
	}
	if failed > 0 {
		_, _ = fmt.Fprintf(stderr, "%d npm package(s) are not under an allowed license (docs/LICENSING.md).\n", failed)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "All %d npm packages declare an allowed license.\n", len(pkgs))
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
