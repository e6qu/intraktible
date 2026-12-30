// SPDX-License-Identifier: AGPL-3.0-or-later

// Command depcooldown fails when the repository depends on a package version
// that has been public for less than the cooldown, 72 hours by default.
//
// A compromised release is usually noticed and withdrawn within days, so a
// version nobody has had time to look at is not adopted. The check covers:
//
//	Go modules  every requirement in go.mod, and every tool a tracked build file
//	            runs as `module/path@version`; a tool at @latest fails outright
//	npm         every registry package in web/package-lock.json
//	Actions     every action a workflow runs from another repository; one that
//	            is not pinned to a full commit with its release named in a
//	            trailing comment fails outright
//	Terraform   every provider a tracked .terraform.lock.hcl pins, and the
//	            terraform program a workflow installs; a directory that requires
//	            providers without a lock file naming each fails outright
//	Node.js     the release a workflow installs, which must be an exact version
//
// Age is taken from the registry, never from the package. For npm it is the
// publish time registry.npmjs.org records; for an action, the time GitHub
// published the release, whose tag must point at the pinned commit (GitHub
// keeps no public record of a tag moved later, so that is not detected); for a
// Terraform provider, the publish time registry.terraform.io records; for
// Node.js, the release date in nodejs.org's index. A Go
// module's own metadata carries
// only a commit time, which its author can backdate, so the check uses the
// module's position in the append-only checksum log instead (sum.golang.org):
// index.golang.org says which versions the proxy first served just after the
// cutoff, their records mark where the cutoff falls in the log, and a
// dependency recorded at or after that mark is too new.
//
// A fix for a serious vulnerability must not wait. An entry in
// .dependency-cooldown.json lifts the cooldown for one exact version when it
// names a GitHub advisory, and api.osv.dev confirms that the advisory covers
// that package, is rated HIGH or CRITICAL, and is fixed at or before that
// version. The severity is read from the advisory, not from the entry.
//
// Run it with `make cooldown`.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// dep is one pinned package version and the file that pins it.
type dep struct {
	// Ecosystem is "Go", "npm" or "GitHub Actions", spelled as OSV spells them,
	// or "Terraform" (a provider), "Terraform CLI" or "Node.js".
	Ecosystem string
	Name      string // module path, tool package path, npm package name, owner/repo, or provider namespace/type
	Version   string
	Source    string
	// Commit is the commit an action is pinned to; Version is the release it names.
	Commit string
	// Tool marks a Go command run as package@version: its module path is a
	// prefix of Name rather than Name itself.
	Tool bool
}

func (d dep) String() string { return d.Ecosystem + " " + d.Name + "@" + d.Version }

// override lifts the cooldown for one exact version because of one advisory.
type override struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	Advisory  string `json:"advisory"`
	Reason    string `json:"reason"`
}

type config struct {
	goMod     string
	npmLock   string
	overrides string
	minAge    time.Duration
	goSrc     goSources
	npm       string
	github    string
	terraform string
	node      string
	osv       string
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	c := config{}
	fs := flag.NewFlagSet("depcooldown", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&c.goMod, "go-mod", "go.mod", "the go.mod to check")
	fs.StringVar(&c.npmLock, "npm-lock", "web/package-lock.json", "the npm lock file to check")
	fs.StringVar(&c.overrides, "overrides", ".dependency-cooldown.json", "the advisory overrides file")
	fs.DurationVar(&c.minAge, "min-age", 72*time.Hour, "how long a version must have been public")
	fs.StringVar(&c.goSrc.index, "go-index", "https://index.golang.org", "the Go module index")
	fs.StringVar(&c.goSrc.sumdb, "go-sumdb", "https://sum.golang.org", "the Go checksum database")
	fs.StringVar(&c.goSrc.proxy, "go-proxy", "https://proxy.golang.org", "the Go module proxy")
	fs.StringVar(&c.npm, "npm-registry", "https://registry.npmjs.org", "the npm registry")
	fs.StringVar(&c.github, "github", "https://api.github.com", "the GitHub API; GITHUB_TOKEN, when set, authenticates to it")
	fs.StringVar(&c.terraform, "terraform-registry", "https://registry.terraform.io", "the Terraform provider registry")
	fs.StringVar(&c.node, "node-dist", "https://nodejs.org/dist", "the Node.js release index")
	fs.StringVar(&c.osv, "osv", "https://api.osv.dev", "the OSV API")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if c.minAge <= 0 {
		return c, errors.New("-min-age must be positive")
	}
	return c, nil
}

// buildFiles returns the tracked files that may run a Go tool by version or
// an action from another repository.
func buildFiles() (map[string]string, error) {
	out, err := exec.Command("git", "ls-files", "--",
		"Makefile", "Dockerfile", ".pre-commit-config.yaml", ".github/workflows", "scripts").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	files := map[string]string{}
	for _, name := range strings.Fields(string(out)) {
		text, err := os.ReadFile(name) // #nosec G304 -- names come from git's own file list
		if err != nil {
			return nil, err
		}
		files[name] = string(text)
	}
	return files, nil
}

// collect reads every pinned dependency the check covers.
func collect(c config) ([]dep, []string, error) {
	goMod, err := os.ReadFile(c.goMod)
	if err != nil {
		return nil, nil, err
	}
	deps, err := parseGoMod(c.goMod, string(goMod))
	if err != nil {
		return nil, nil, err
	}
	files, err := buildFiles()
	if err != nil {
		return nil, nil, err
	}
	tools, latest := findTools(files)
	deps = append(deps, tools...)
	actions, loose := findActions(files)
	deps = append(deps, actions...)
	var unpinned []string
	for _, u := range latest {
		unpinned = append(unpinned, u+": pin an exact version; @latest adopts a release the moment it appears")
	}
	for _, u := range loose {
		unpinned = append(unpinned, u+": pin the full commit and name its release, as in `owner/repo@<commit> # v1.2.3`")
	}
	cli, floating := findTerraformCLI(files)
	deps = append(deps, cli...)
	for _, u := range floating {
		unpinned = append(unpinned, u+": pin an exact version, as in `terraform_version: 1.2.3`")
	}
	node, majors := findNode(files)
	deps = append(deps, node...)
	for _, u := range majors {
		unpinned = append(unpinned, u+": pin an exact release, as in `node-version: '1.2.3'`")
	}
	configuration, err := terraformFiles()
	if err != nil {
		return nil, nil, err
	}
	providers, unlocked, err := findTerraform(configuration)
	if err != nil {
		return nil, nil, err
	}
	deps = append(deps, providers...)
	for _, u := range unlocked {
		unpinned = append(unpinned, u+": run `terraform init` there and commit "+terraformLockName)
	}
	lock, err := os.ReadFile(c.npmLock)
	if err != nil {
		return nil, nil, err
	}
	npm, err := parseNPMLock(c.npmLock, lock)
	if err != nil {
		return nil, nil, err
	}
	return append(deps, npm...), unpinned, nil
}

func readOverrides(path string) ([]override, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- an operator-chosen repository file
	if err != nil {
		return nil, err
	}
	var file struct {
		Overrides []override `json:"overrides"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, o := range file.Overrides {
		if o.Ecosystem == "" || o.Name == "" || o.Version == "" || o.Advisory == "" || o.Reason == "" {
			return nil, fmt.Errorf("%s: override %d needs ecosystem, name, version, advisory and reason", path, i)
		}
	}
	return file.Overrides, nil
}

// finding is one dependency younger than the cooldown, and how that is known.
type finding struct {
	dep
	Detail string
}

// young returns the dependencies first published after cutoff.
func young(ctx context.Context, r *registries, c config, deps []dep, cutoff, now time.Time) ([]finding, error) {
	var goDeps, npmDeps, actions, terraform, node []dep
	for _, d := range deps {
		switch d.Ecosystem {
		case "Go":
			goDeps = append(goDeps, d)
		case "npm":
			npmDeps = append(npmDeps, d)
		case actionsEcosystem:
			actions = append(actions, d)
		case terraformEcosystem, terraformCLIEcosystem:
			terraform = append(terraform, d)
		case nodeEcosystem:
			node = append(node, d)
		default:
			return nil, fmt.Errorf("%s: unknown ecosystem", d)
		}
	}
	found, err := r.youngGo(ctx, c.goSrc, goDeps, cutoff)
	if err != nil {
		return nil, fmt.Errorf("go modules: %w", err)
	}
	npm, err := r.youngNPM(ctx, c.npm, npmDeps, cutoff, now)
	if err != nil {
		return nil, fmt.Errorf("npm registry: %w", err)
	}
	found = append(found, npm...)
	released, err := r.youngActions(ctx, c.github, actions, cutoff, now)
	if err != nil {
		return nil, fmt.Errorf("github actions: %w", err)
	}
	found = append(found, released...)
	provided, err := r.youngTerraform(ctx, c.terraform, c.github, terraform, cutoff, now)
	if err != nil {
		return nil, fmt.Errorf("terraform: %w", err)
	}
	found = append(found, provided...)
	runtimes, err := r.youngNode(ctx, c.node, node, cutoff, now)
	if err != nil {
		return nil, fmt.Errorf("node.js: %w", err)
	}
	found = append(found, runtimes...)
	sort.Slice(found, func(i, j int) bool { return found[i].String() < found[j].String() })
	return found, nil
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	c, err := parseFlags(args, stderr)
	if err != nil {
		return 2
	}
	fail := func(err error) int {
		_, _ = fmt.Fprintln(stderr, "depcooldown:", err)
		return 1
	}
	deps, unpinned, err := collect(c)
	if err != nil {
		return fail(err)
	}
	if len(deps) == 0 {
		return fail(errors.New("found no dependencies; the check is not looking at anything"))
	}
	overrides, err := readOverrides(c.overrides)
	if err != nil {
		return fail(err)
	}
	r := &registries{client: &http.Client{Timeout: 60 * time.Second}, indexBackoff: 5 * time.Second,
		githubAPI: c.github, githubToken: os.Getenv("GITHUB_TOKEN")}
	now := time.Now().UTC()
	found, err := young(ctx, r, c, deps, now.Add(-c.minAge), now)
	if err != nil {
		return fail(err)
	}
	failed := len(unpinned)
	for _, u := range unpinned {
		_, _ = fmt.Fprintf(stdout, "UNPINNED  %s\n", u)
	}
	used := map[int]bool{}
	for _, f := range found {
		i := matchOverride(overrides, f.dep)
		if i < 0 {
			_, _ = fmt.Fprintf(stdout, "YOUNG     %s (%s): %s; needs %s\n", f.dep, f.Source, f.Detail, c.minAge)
			failed++
			continue
		}
		used[i] = true
		if err := r.verifyOverride(ctx, c.osv, overrides[i]); err != nil {
			_, _ = fmt.Fprintf(stdout, "REFUSED   %s (%s): %s; override not accepted: %v\n", f.dep, f.Source, f.Detail, err)
			failed++
			continue
		}
		_, _ = fmt.Fprintf(stdout, "OVERRIDE  %s (%s): %s; allowed by %s\n", f.dep, f.Source, f.Detail, overrides[i].Advisory)
	}
	for i, o := range overrides {
		if !used[i] {
			_, _ = fmt.Fprintf(stdout, "SPENT     the override for %s %s@%s no longer applies; remove it from %s\n",
				o.Ecosystem, o.Name, o.Version, c.overrides)
			failed++
		}
	}
	if failed > 0 {
		_, _ = fmt.Fprintf(stderr, "%d dependency problem(s). Use the newest version that has been public for %s, "+
			"or record a HIGH or CRITICAL advisory in %s.\n", failed, c.minAge, c.overrides)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "All %d pinned dependencies have been public for at least %s.\n", len(deps), c.minAge)
	return 0
}

func matchOverride(overrides []override, d dep) int {
	for i, o := range overrides {
		if o.Ecosystem == d.Ecosystem && o.Name == d.Name && o.Version == d.Version {
			return i
		}
	}
	return -1
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}
