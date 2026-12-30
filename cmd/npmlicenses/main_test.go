// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPermitted(t *testing.T) {
	allowed := map[string]bool{"MIT": true, "Apache-2.0": true, "GPL-3.0-or-later": true}
	cases := []struct {
		license string
		want    bool
		wantErr bool
	}{
		{"MIT", true, false},
		{"SSPL-1.0", false, false},
		{"(MIT OR SSPL-1.0)", true, false},
		{"MIT AND SSPL-1.0", false, false},
		{"MIT AND Apache-2.0", true, false},
		{"SSPL-1.0 OR (MIT AND Apache-2.0)", true, false},
		{"(SSPL-1.0 OR MIT) AND BUSL-1.1", false, false},
		// AND binds tighter than OR.
		{"SSPL-1.0 AND BUSL-1.1 OR MIT", true, false},
		{"Apache-2.0 WITH LLVM-exception", true, false},
		{"GPL-2.0-only WITH Classpath-exception-2.0", false, false},
		{"", false, true},
		{"MIT OR", false, true},
		{"(MIT", false, true},
		{"MIT Apache-2.0", false, true},
		{"MIT WITH", false, true},
		{"SEE LICENSE IN LICENSE.txt", false, true},
	}
	for _, c := range cases {
		got, err := permitted(c.license, allowed)
		if got != c.want || (err != nil) != c.wantErr {
			t.Errorf("permitted(%q) = %v, %v; want %v, error %v", c.license, got, err, c.want, c.wantErr)
		}
	}
}

func TestRunReportsEveryPackageItCannotAccept(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "package-lock.json")
	if err := os.WriteFile(lock, []byte(`{"lockfileVersion":3,"packages":{
		"":{"name":"app","license":"AGPL-3.0-or-later"},
		"node_modules/fine":{"version":"1.0.0","license":"MIT"},
		"node_modules/dual":{"version":"2.0.0","license":"(MIT OR SSPL-1.0)","dev":true},
		"node_modules/a/node_modules/@scope/closed":{"version":"3.0.0","license":"SSPL-1.0"},
		"node_modules/silent":{"version":"4.0.0","dev":true},
		"node_modules/legacy":{"version":"5.0.0","license":{"type":"MIT"}},
		"node_modules/workspace":{"link":true}
	}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs strings.Builder
	if code := run([]string{"-lock", lock, "-allowed", "MIT, ISC"}, &out, &errs); code != 1 {
		t.Fatalf("exit = %d, want 1\n%s%s", code, out.String(), errs.String())
	}
	for _, want := range []string{
		"DISALLOWED  @scope/closed@3.0.0 (shipped): SSPL-1.0",
		`UNREADABLE  silent@4.0.0 (dev-only): license "": no license recorded`,
		"UNREADABLE  legacy@5.0.0 (shipped)",
		"3 npm package(s)",
	} {
		if !strings.Contains(out.String()+errs.String(), want) {
			t.Errorf("output lacks %q:\n%s%s", want, out.String(), errs.String())
		}
	}
	for _, clean := range []string{"fine@", "dual@", "workspace"} {
		if strings.Contains(out.String(), clean) {
			t.Errorf("%s must pass:\n%s", clean, out.String())
		}
	}

	out.Reset()
	errs.Reset()
	if code := run([]string{"-lock", lock, "-allowed", ""}, &out, &errs); code != 2 {
		t.Fatalf("an empty allowlist must be a usage error, got %d", code)
	}
}
