// SPDX-License-Identifier: AGPL-3.0-or-later

package eventlog_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// crossTenantReads lists the command-package functions that read the log across
// every tenant on purpose, and why. Anything else that reads the whole log, or a
// whole stream, must narrow it to the caller's organization and workspace.
var crossTenantReads = map[string]string{
	"tenancy/command.fold": "the control plane folds organizations themselves, which no tenant contains: " +
		"an operator's command about another organization is recorded under the operator's own",
	"decision-engine/command.RecoverInterrupted": "recovery cannot know which tenant holds an interrupted decision; " +
		"collectDecisionGenerations keys every generation by organization and workspace",
}

// TestCommandFoldsAreTenantScoped reads every command package in the repository.
// A command decides from what it folds, so a fold that ignores the envelope's
// organization and workspace lets one tenant's history decide another tenant's
// command. ReadTenantStream is scoped by construction; a function that calls
// Read or ReadStream on the log must filter on both Org and Workspace itself.
func TestCommandFoldsAreTenantScoped(t *testing.T) {
	root := filepath.Join("..", "..")
	seen := map[string]bool{}
	checked := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "node_modules" || name == "web" || (strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Base(filepath.Dir(path)) != "command" || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			wide, org, workspace := false, false, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					if sel, ok := n.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Read" || sel.Sel.Name == "ReadStream") && isLog(sel.X) {
						wide = true
					}
				case *ast.SelectorExpr:
					org = org || n.Sel.Name == "Org"
					workspace = workspace || n.Sel.Name == "Workspace"
				}
				return true
			})
			if !wide {
				continue
			}
			checked++
			name := filepath.ToSlash(rel) + "." + fn.Name.Name
			if _, listed := crossTenantReads[name]; listed {
				seen[name] = true
				continue
			}
			if !org || !workspace {
				t.Errorf("%s reads the log across tenants and never filters on Org and Workspace; "+
					"fold through ReadTenantStream, or list it in crossTenantReads with the reason", name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("found no command function that reads the log; the walk is not looking at the repository")
	}
	var stale []string
	for name := range crossTenantReads {
		if !seen[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	for _, name := range stale {
		t.Errorf("crossTenantReads lists %s, which no longer reads the log across tenants; remove it", name)
	}
}

// isLog reports whether an expression names an event log: `log`, or a field of
// that name such as `h.log`.
func isLog(x ast.Expr) bool {
	switch x := x.(type) {
	case *ast.Ident:
		return x.Name == "log"
	case *ast.SelectorExpr:
		return x.Sel.Name == "log"
	}
	return false
}
