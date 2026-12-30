// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFindNodeRequiresAnExactRelease(t *testing.T) {
	releases, unpinned := findNode(map[string]string{
		".github/workflows/ci.yml": "        with:\n          node-version: '26.15.1'\n" +
			"        with:\n          node-version: '26.15.1'\n",
		".github/workflows/pages.yml": "        with:\n          node-version: '26'\n",
		".github/workflows/old.yml":   "        with:\n          node-version: lts/*\n",
		"scripts/not-a-workflow.sh":   "node-version: 1\n",
	})
	if len(releases) != 1 || releases[0].String() != "Node.js node@26.15.1" {
		t.Fatalf("releases = %+v", releases)
	}
	want := "node-version: 26 (.github/workflows/pages.yml)|node-version: lts/* (.github/workflows/old.yml)"
	if strings.Join(unpinned, "|") != want {
		t.Fatalf("unpinned = %q, want %q", unpinned, want)
	}
}

func TestYoungNodeCountsAReleaseFromTheEndOfItsDay(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-72 * time.Hour) // 2026-12-27T12:00Z
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/index.json" {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write([]byte(`[
			{"version":"v26.16.0","date":"2026-12-27"},
			{"version":"v26.15.2","date":"2026-12-26"},
			{"version":"v26.15.1","date":"2026-12-17"}]`))
	}))
	defer srv.Close()
	release := func(version string) dep {
		return dep{Ecosystem: nodeEcosystem, Name: "node", Version: version, Source: "ci.yml"}
	}

	// 26.16.0 may have appeared late on the 27th, inside the cooldown; 26.15.2
	// was public for the whole of the 27th at the latest.
	found, err := testRegistries().youngNode(context.Background(), srv.URL,
		[]dep{release("26.16.0"), release("26.15.2"), release("26.15.1")}, cutoff, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Version != "26.16.0" || !strings.Contains(found[0].Detail, "released on 2026-12-27") {
		t.Fatalf("young = %+v, want only 26.16.0", found)
	}

	_, err = testRegistries().youngNode(context.Background(), srv.URL, []dep{release("99.0.0")}, cutoff, now)
	if err == nil || !strings.Contains(err.Error(), "does not list it") {
		t.Fatalf("an unknown release: err = %v", err)
	}
}
