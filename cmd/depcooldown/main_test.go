// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseGoModReadsEveryRequirement(t *testing.T) {
	deps, err := parseGoMod("go.mod", `module example.org/app

go 1.27.4

require (
	example.org/direct v1.2.3
	example.org/indirect/v2 v2.0.0-20260101000000-abcdefabcdef // indirect
)

require example.org/single v0.1.0
`)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(deps))
	for _, d := range deps {
		got = append(got, d.String())
	}
	want := "Go golang.org/toolchain@v0.0.1-go1.27.4.linux-amd64 Go example.org/direct@v1.2.3 Go example.org/indirect/v2@v2.0.0-20260101000000-abcdefabcdef Go example.org/single@v0.1.0"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %v", got)
	}
}

func TestParseGoModRefusesReplace(t *testing.T) {
	_, err := parseGoMod("go.mod", "module m\n\ngo 1.27.4\n\nrequire example.org/a v1.0.0\n\nreplace example.org/a => ../a\n")
	if err == nil || !strings.Contains(err.Error(), "replace") {
		t.Fatalf("want a replace refusal, got %v", err)
	}
}

func TestFindToolsSeparatesPinnedFromLatest(t *testing.T) {
	tools, unpinned := findTools(map[string]string{
		"Makefile": "lint:\n\tgo run example.org/lint/v2/cmd/lint@v2.1.0 run\n\tgo run example.org/scan@latest ./...\n",
		"ci.yml": "      - uses: actions/checkout@9c091bb21b7c1c1d1991bb908d89e4e9dddfe3e0 # v7.0.0\n" +
			"    image: public.ecr.aws/docker/library/postgres:16@sha256:" + strings.Repeat("a", 64) + "\n",
	})
	if len(tools) != 1 || tools[0].String() != "Go example.org/lint/v2/cmd/lint@v2.1.0" || !tools[0].Tool {
		t.Fatalf("tools = %+v", tools)
	}
	if len(unpinned) != 1 || unpinned[0] != "example.org/scan@latest (Makefile)" {
		t.Fatalf("unpinned = %v", unpinned)
	}
}

func TestParseNPMLock(t *testing.T) {
	deps, err := parseNPMLock("lock.json", []byte(`{"lockfileVersion":3,"packages":{
		"":{"name":"app"},
		"node_modules/@scope/pkg":{"version":"1.0.0","resolved":"https://registry.npmjs.org/@scope/pkg/-/pkg-1.0.0.tgz"},
		"node_modules/a/node_modules/b":{"version":"2.0.0","resolved":"https://registry.npmjs.org/b/-/b-2.0.0.tgz"},
		"node_modules/alias":{"name":"real","version":"3.0.0","resolved":"https://registry.npmjs.org/real/-/real-3.0.0.tgz"},
		"node_modules/bundled":{"version":"4.0.0","inBundle":true},
		"node_modules/linked":{"link":true,"resolved":"../linked"}
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(deps))
	for _, d := range deps {
		got = append(got, d.Name+"@"+d.Version)
	}
	if strings.Join(got, " ") != "@scope/pkg@1.0.0 b@2.0.0 real@3.0.0" {
		t.Fatalf("got %v", got)
	}
}

func TestParseNPMLockRefusesNonRegistrySource(t *testing.T) {
	_, err := parseNPMLock("lock.json", []byte(`{"lockfileVersion":3,"packages":{
		"node_modules/x":{"version":"1.0.0","resolved":"git+ssh://git@example.org/x.git#abc"}}}`))
	if err == nil || !strings.Contains(err.Error(), "not the npm registry") {
		t.Fatalf("want a refusal, got %v", err)
	}
}

func TestCompareSemver(t *testing.T) {
	ordered := []string{"0.9.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "v1.0.0", "1.0.1+build", "1.10.0", "2.0.0"}
	for i := 1; i < len(ordered); i++ {
		lo, okLo := parseSemver(ordered[i-1])
		hi, okHi := parseSemver(ordered[i])
		if !okLo || !okHi {
			t.Fatalf("cannot parse %s or %s", ordered[i-1], ordered[i])
		}
		if compareSemver(lo, hi) >= 0 || compareSemver(hi, lo) <= 0 {
			t.Errorf("%s should sort before %s", ordered[i-1], ordered[i])
		}
	}
	if _, ok := parseSemver("1.2"); ok {
		t.Error("1.2 is not a semantic version")
	}
}

// fakeGo serves a checksum log of the given size, an index that lists the
// calibration versions, and a proxy that knows the given modules.
func fakeGo(t *testing.T, size int64, records map[string]int64, calibrationKeys []string, modules map[string]bool) goSources {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == "/latest":
			_, _ = fmt.Fprintf(w, "go.sum database tree\n%d\nhash\n", size)
		case req.URL.Path == "/index":
			for _, key := range calibrationKeys {
				path, version, _ := strings.Cut(key, "@")
				_, _ = fmt.Fprintf(w, `{"Path":%q,"Version":%q,"Timestamp":"2026-01-01T00:00:00Z"}`+"\n", path, version)
			}
		case strings.HasPrefix(req.URL.Path, "/lookup/"):
			record, ok := records[strings.TrimPrefix(req.URL.Path, "/lookup/")]
			if !ok {
				http.NotFound(w, req)
				return
			}
			_, _ = fmt.Fprintf(w, "%d\nmodule lines\n", record)
		case strings.HasSuffix(req.URL.Path, ".info"):
			module, _, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/@v/")
			if !modules[module] {
				http.NotFound(w, req)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(srv.Close)
	return goSources{index: srv.URL, sumdb: srv.URL, proxy: srv.URL}
}

func testRegistries() *registries {
	return &registries{client: &http.Client{Timeout: 5 * time.Second}, indexBackoff: time.Millisecond}
}

func TestYoungGoComparesWithTheCutoffRecord(t *testing.T) {
	records := map[string]int64{
		"example.org/old@v1.0.0":         50,
		"example.org/new@v2.0.0":         150,
		"example.org/!upper@v1.0.0":      99,
		"example.org/tools@v0.3.0":       160,
		"example.org/calibration@v1.0.0": 999, // created by the lookup itself: at the end of the log
	}
	calibrationKeys := []string{"example.org/calibration@v1.0.0"}
	for i := range 6 {
		key := fmt.Sprintf("example.org/c%d@v1.0.0", i)
		records[key] = int64(100 + i)
		calibrationKeys = append(calibrationKeys, key)
	}
	src := fakeGo(t, 900, records, calibrationKeys, map[string]bool{"example.org/tools": true})
	deps := []dep{
		{Ecosystem: "Go", Name: "example.org/old", Version: "v1.0.0"},
		{Ecosystem: "Go", Name: "example.org/new", Version: "v2.0.0"},
		{Ecosystem: "Go", Name: "example.org/Upper", Version: "v1.0.0"},
		{Ecosystem: "Go", Name: "example.org/tools/cmd/thing", Version: "v0.3.0", Tool: true},
	}
	found, err := testRegistries().youngGo(context.Background(), src, deps, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(found))
	for _, f := range found {
		got = append(got, f.Name)
	}
	if strings.Join(got, " ") != "example.org/new example.org/tools/cmd/thing" {
		t.Fatalf("young = %v, want the two versions recorded at or after the cutoff record 100", got)
	}
}

func TestYoungGoFailsWhenTheCutoffCannotBePlaced(t *testing.T) {
	// Every calibration version was first recorded by this lookup (at or past
	// the log size read beforehand), so none says where the cutoff lies.
	records := map[string]int64{"example.org/dep@v1.0.0": 10}
	var keys []string
	for i := range 6 {
		key := fmt.Sprintf("example.org/c%d@v1.0.0", i)
		records[key] = int64(900 + i)
		keys = append(keys, key)
	}
	src := fakeGo(t, 900, records, keys, nil)
	_, err := testRegistries().youngGo(context.Background(), src,
		[]dep{{Ecosystem: "Go", Name: "example.org/dep", Version: "v1.0.0"}}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "cannot place the cutoff") {
		t.Fatalf("want a calibration failure, got %v", err)
	}
}

func TestYoungGoFailsOnAnUnknownVersion(t *testing.T) {
	records := map[string]int64{}
	var keys []string
	for i := range 6 {
		key := fmt.Sprintf("example.org/c%d@v1.0.0", i)
		records[key] = int64(100 + i)
		keys = append(keys, key)
	}
	src := fakeGo(t, 900, records, keys, nil)
	_, err := testRegistries().youngGo(context.Background(), src,
		[]dep{{Ecosystem: "Go", Name: "example.org/missing", Version: "v1.0.0"}}, time.Now())
	if err == nil {
		t.Fatal("a version the checksum log does not know must fail the check, not pass it")
	}
}

func TestYoungNPMReadsPublishTimesOnlyForRecentlyChangedPackages(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-72 * time.Hour)
	longFetches := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		short := strings.Contains(req.Header.Get("Accept"), "install-v1")
		switch req.URL.EscapedPath() {
		case "/quiet":
			if !short {
				longFetches["quiet"]++
			}
			_, _ = w.Write([]byte(`{"modified":"2026-11-01T00:00:00Z"}`))
		case "/@scope%2Fbusy":
			if short {
				_, _ = w.Write([]byte(`{"modified":"2026-12-30T08:00:00Z"}`))
				return
			}
			longFetches["busy"]++
			_, _ = w.Write([]byte(`{"time":{"1.0.0":"2026-10-01T00:00:00Z","1.1.0":"2026-12-30T08:00:00Z"}}`))
		default:
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	deps := []dep{
		{Ecosystem: "npm", Name: "quiet", Version: "9.9.9"},
		{Ecosystem: "npm", Name: "@scope/busy", Version: "1.0.0"},
		{Ecosystem: "npm", Name: "@scope/busy", Version: "1.1.0"},
	}
	found, err := testRegistries().youngNPM(context.Background(), srv.URL, deps, cutoff, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Name != "@scope/busy" || found[0].Version != "1.1.0" {
		t.Fatalf("young = %+v, want only @scope/busy@1.1.0", found)
	}
	if !strings.Contains(found[0].Detail, "4h0m0s ago") {
		t.Errorf("detail = %q", found[0].Detail)
	}
	if longFetches["quiet"] != 0 || longFetches["busy"] != 1 {
		t.Errorf("full documents fetched: %v", longFetches)
	}
}

func TestVerifyOverride(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id := strings.TrimPrefix(req.URL.Path, "/v1/vulns/")
		severity := map[string]string{"GHSA-high-0000-0000": "HIGH", "GHSA-mode-0000-0000": "MODERATE"}[id]
		if severity == "" {
			http.NotFound(w, req)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":%q,"database_specific":{"severity":%q},"affected":[
			{"package":{"ecosystem":"Go","name":"example.org/lib"},
			 "ranges":[{"events":[{"introduced":"0"},{"fixed":"1.4.2"}]}]}]}`, id, severity)
	}))
	defer srv.Close()
	base := override{Ecosystem: "Go", Name: "example.org/lib", Version: "v1.4.2", Advisory: "GHSA-high-0000-0000", Reason: "r"}
	cases := []struct {
		name   string
		change func(*override)
		want   string // a fragment of the refusal, or "" when the override must be accepted
	}{
		{"the fixed version", func(*override) {}, ""},
		{"a later version", func(o *override) { o.Version = "v1.5.0" }, ""},
		{"a tool inside the module", func(o *override) { o.Name = "example.org/lib/cmd/tool" }, ""},
		{"a version before the fix", func(o *override) { o.Version = "v1.4.1" }, "does not list"},
		{"another package", func(o *override) { o.Name = "example.org/other" }, "does not list"},
		{"another ecosystem", func(o *override) { o.Ecosystem = "npm" }, "does not list"},
		{"a moderate advisory", func(o *override) { o.Advisory = "GHSA-mode-0000-0000" }, "only HIGH and CRITICAL"},
		{"an advisory without a rating", func(o *override) { o.Advisory = "GO-2026-0001" }, "not a GitHub advisory"},
		{"an advisory that does not exist", func(o *override) { o.Advisory = "GHSA-none-0000-0000" }, "HTTP 404"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := base
			tc.change(&o)
			err := testRegistries().verifyOverride(context.Background(), srv.URL, o)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("want a refusal mentioning %q, got %v", tc.want, err)
			}
		})
	}
}

func TestFindActionsRequiresACommitAndANamedRelease(t *testing.T) {
	sha := strings.Repeat("a", 40)
	actions, unpinned := findActions(map[string]string{
		".github/workflows/ci.yml": "jobs:\n  a:\n    steps:\n" +
			"      - uses: actions/checkout@" + sha + " # v7.0.1\n" +
			"      - uses: actions/checkout@" + sha + " # v7.0.1\n" +
			"      - uses: owner/repo/sub/dir@" + sha + " # v1.2.3\n" +
			"      - uses: loose/tag@v4\n" +
			"      - uses: no/comment@" + sha + "\n" +
			"      - uses: ./.github/actions/local\n" +
			"    uses: reusable/flows/.github/workflows/x.yml@main\n",
		"scripts/not-a-workflow.sh": "uses: ignored/here@v1\n",
	})
	if len(actions) != 2 || actions[0].Name != "actions/checkout" || actions[0].Version != "v7.0.1" ||
		actions[0].Commit != sha || actions[1].Name != "owner/repo" {
		t.Fatalf("actions = %+v", actions)
	}
	want := []string{
		"loose/tag@v4 (.github/workflows/ci.yml)",
		"no/comment@" + sha + " (.github/workflows/ci.yml)",
		"reusable/flows/.github/workflows/x.yml@main (.github/workflows/ci.yml)",
	}
	if strings.Join(unpinned, "|") != strings.Join(want, "|") {
		t.Fatalf("unpinned = %q, want %q", unpinned, want)
	}
}

func TestYoungActions(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-72 * time.Hour)
	pinned, moved := strings.Repeat("a", 40), strings.Repeat("b", 40)
	// The check asks about several actions at once, so requests overlap.
	var token atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		token.Store(req.Header.Get("Authorization"))
		body, ok := map[string]string{
			"/repos/o/settled/releases/tags/v1.0.0": `{"published_at":"2026-12-01T00:00:00Z"}`,
			"/repos/o/settled/git/ref/tags/v1.0.0":  `{"object":{"type":"commit","sha":"` + pinned + `"}}`,
			"/repos/o/fresh/releases/tags/v2.0.0":   `{"published_at":"2026-12-30T06:00:00Z"}`,
			// An annotated tag: the reference names a tag object, which names the commit.
			"/repos/o/fresh/git/ref/tags/v2.0.0":                 `{"object":{"type":"tag","sha":"` + strings.Repeat("c", 40) + `"}}`,
			"/repos/o/fresh/git/tags/" + strings.Repeat("c", 40): `{"object":{"type":"commit","sha":"` + pinned + `"}}`,
			"/repos/o/moved/releases/tags/v3.0.0":                `{"published_at":"2026-12-01T00:00:00Z"}`,
			"/repos/o/moved/git/ref/tags/v3.0.0":                 `{"object":{"type":"commit","sha":"` + moved + `"}}`,
			"/repos/o/draft/releases/tags/v4.0.0":                `{"draft":true}`,
		}[req.URL.Path]
		if !ok {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	r := testRegistries()
	r.githubAPI, r.githubToken = srv.URL, "secret"
	action := func(repo, version string) dep {
		return dep{Ecosystem: actionsEcosystem, Name: "o/" + repo, Version: version, Commit: pinned, Source: "ci.yml"}
	}

	found, err := r.youngActions(context.Background(), srv.URL, []dep{action("settled", "v1.0.0"), action("fresh", "v2.0.0")}, cutoff, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Name != "o/fresh" || !strings.Contains(found[0].Detail, "6h0m0s ago") {
		t.Fatalf("young = %+v, want only o/fresh", found)
	}
	if got := token.Load(); got != "Bearer secret" {
		t.Errorf("Authorization = %q", got)
	}

	for repo, want := range map[string]string{
		"moved/v3.0.0":   "is not the commit tag v3.0.0 points at",
		"draft/v4.0.0":   "is not published",
		"missing/v5.0.0": "HTTP 404",
	} {
		name, version, _ := strings.Cut(repo, "/")
		_, err := r.youngActions(context.Background(), srv.URL, []dep{action(name, version)}, cutoff, now)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", repo, err, want)
		}
	}
}

func TestTheGitHubTokenIsSentOnlyToGitHub(t *testing.T) {
	var got string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		got = req.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer other.Close()
	r := testRegistries()
	r.githubAPI, r.githubToken = "https://api.github.example", "secret"
	var into struct{}
	if err := r.getJSON(context.Background(), other.URL+"/anything", "", &into); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatalf("the token reached another host: %q", got)
	}
}
