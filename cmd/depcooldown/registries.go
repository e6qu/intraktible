// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	workers        = 12
	calibration    = 25 // module versions sampled to place the cutoff in the checksum log
	minCalibration = 5
)

type registries struct {
	client       *http.Client
	indexBackoff time.Duration
	// githubToken, when set, is sent to githubAPI and nowhere else.
	githubAPI   string
	githubToken string
}

// statusError is a response other than 200 OK.
type statusError struct {
	url  string
	code int
}

func (e statusError) Error() string { return fmt.Sprintf("GET %s: HTTP %d", e.url, e.code) }

// result is one outcome of a parallel call.
type result[T any] struct {
	value T
	err   error
}

// parallel calls fn for every item on a bounded number of goroutines and
// returns the outcomes in the items' order.
func parallel[I, T any](items []I, fn func(I) (T, error)) []result[T] {
	out := make([]result[T], len(items))
	indexes := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range indexes {
				value, err := fn(items[i])
				out[i] = result[T]{value: value, err: err}
			}
		}()
	}
	for i := range items {
		indexes <- i
	}
	close(indexes)
	wg.Wait()
	return out
}

func (r *registries) get(ctx context.Context, rawURL, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "intraktible-depcooldown")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if r.githubToken != "" && r.githubAPI != "" && strings.HasPrefix(rawURL, r.githubAPI+"/") {
		req.Header.Set("Authorization", "Bearer "+r.githubToken)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, statusError{url: rawURL, code: resp.StatusCode}
	}
	return resp, nil
}

func (r *registries) getJSON(ctx context.Context, rawURL, accept string, into any) error {
	resp, err := r.get(ctx, rawURL, accept)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		return fmt.Errorf("GET %s: %w", rawURL, err)
	}
	return nil
}

// indexEntry is one line of the Go module index: a module version and the time
// the proxy first served it.
type indexEntry struct {
	Path      string
	Version   string
	Timestamp time.Time
}

// goSources are the three public Go services the check reads.
type goSources struct {
	index string // index.golang.org: when the proxy first served a version
	sumdb string // sum.golang.org: the append-only checksum log
	proxy string // proxy.golang.org: which path prefix is a module
}

// escapeModule spells a module path or version the way the proxy and the
// checksum database expect: an upper-case letter becomes "!" and its lower case.
func escapeModule(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= 'A' && c <= 'Z' {
			b.WriteByte('!')
			c += 'a' - 'A'
		}
		b.WriteRune(c)
	}
	return b.String()
}

// sumdbRecord returns the position of a module version in the checksum log.
// The log only grows, so a version's position says when it first became public
// and cannot be backdated the way a commit time can.
func (r *registries) sumdbRecord(ctx context.Context, sumdb, module, version string) (int64, error) {
	resp, err := r.get(ctx, sumdb+"/lookup/"+escapeModule(module)+"@"+escapeModule(version), "")
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil {
		return 0, fmt.Errorf("checksum record for %s@%s: %w", module, version, err)
	}
	record, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("checksum record for %s@%s: %w", module, version, err)
	}
	return record, nil
}

// sumdbSize returns how many records the checksum log holds.
func (r *registries) sumdbSize(ctx context.Context, sumdb string) (int64, error) {
	resp, err := r.get(ctx, sumdb+"/latest", "")
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	// The signed tree head is three lines: the log's name, its size, its root hash.
	lines := bufio.NewScanner(resp.Body)
	for range 2 {
		if !lines.Scan() {
			return 0, errors.New("checksum log: the signed tree head has no size line")
		}
	}
	return strconv.ParseInt(strings.TrimSpace(lines.Text()), 10, 64)
}

// indexAfter returns the first module versions the proxy served after since.
// The index limits requests sharply, so a refusal is retried after a pause.
func (r *registries) indexAfter(ctx context.Context, index string, since time.Time) ([]indexEntry, error) {
	rawURL := fmt.Sprintf("%s/index?since=%s&limit=%d", index, url.QueryEscape(since.Format(time.RFC3339Nano)), calibration)
	var resp *http.Response
	var err error
	for attempt := 1; ; attempt++ {
		resp, err = r.get(ctx, rawURL, "")
		var status statusError
		if err == nil || attempt == 5 || !errors.As(err, &status) || status.code != http.StatusTooManyRequests {
			break
		}
		time.Sleep(r.indexBackoff)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var entries []indexEntry
	lines := bufio.NewScanner(resp.Body)
	for lines.Scan() {
		var e indexEntry
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("go index line %q: %w", lines.Text(), err)
		}
		entries = append(entries, e)
	}
	return entries, lines.Err()
}

// cutoffRecord finds where the cutoff falls in the checksum log: the earliest
// record among the module versions the proxy first served just after it. A
// version nobody had asked the checksum database about gets its record only
// when this check asks, at the end of the log; those say nothing about the
// cutoff and are left out.
func (r *registries) cutoffRecord(ctx context.Context, src goSources, cutoff time.Time) (int64, error) {
	size, err := r.sumdbSize(ctx, src.sumdb)
	if err != nil {
		return 0, err
	}
	entries, err := r.indexAfter(ctx, src.index, cutoff)
	if err != nil {
		return 0, err
	}
	records := parallel(entries, func(e indexEntry) (int64, error) {
		return r.sumdbRecord(ctx, src.sumdb, e.Path, e.Version)
	})
	earliest, usable := int64(0), 0
	for _, rec := range records {
		if rec.err != nil || rec.value >= size {
			continue
		}
		if usable == 0 || rec.value < earliest {
			earliest = rec.value
		}
		usable++
	}
	if usable < minCalibration {
		return 0, fmt.Errorf("only %d of the %d module versions served after %s are in the checksum log; "+
			"cannot place the cutoff", usable, len(entries), cutoff.Format(time.RFC3339))
	}
	return earliest, nil
}

// toolModule returns the module that provides a tool's package: the longest
// prefix of the package path that the proxy serves at that version.
func (r *registries) toolModule(ctx context.Context, proxy string, d dep) (string, error) {
	for path := d.Name; strings.Count(path, "/") >= 1; path = path[:strings.LastIndexByte(path, '/')] {
		resp, err := r.get(ctx, proxy+"/"+escapeModule(path)+"/@v/"+escapeModule(d.Version)+".info", "")
		var status statusError
		switch {
		case err == nil:
			_ = resp.Body.Close()
			return path, nil
		case errors.As(err, &status) && (status.code == http.StatusNotFound || status.code == http.StatusGone):
			continue
		default:
			return "", err
		}
	}
	return "", fmt.Errorf("no module provides %s at %s", d.Name, d.Version)
}

// youngGo returns the Go dependencies that entered the checksum log after the
// cutoff.
func (r *registries) youngGo(ctx context.Context, src goSources, deps []dep, cutoff time.Time) ([]finding, error) {
	threshold, err := r.cutoffRecord(ctx, src, cutoff)
	if err != nil {
		return nil, err
	}
	records := parallel(deps, func(d dep) (int64, error) {
		module := d.Name
		if d.Tool {
			var err error
			if module, err = r.toolModule(ctx, src.proxy, d); err != nil {
				return 0, err
			}
		}
		return r.sumdbRecord(ctx, src.sumdb, module, d.Version)
	})
	var found []finding
	var errs []error
	for i, d := range deps {
		switch rec := records[i]; {
		case rec.err != nil:
			errs = append(errs, rec.err)
		case rec.value >= threshold:
			found = append(found, finding{dep: d, Detail: "entered the Go checksum database after the cutoff"})
		}
	}
	return found, errors.Join(errs...)
}

// npmPublished returns when the registry published each wanted version of one
// package, for the versions published after cutoff. The short document carries
// only the time of the package's last change; the long one, fetched only when
// that change is recent, carries the time of every version.
func (r *registries) npmPublished(ctx context.Context, base, name string, versions []string, cutoff time.Time) (map[string]time.Time, error) {
	doc := base + "/" + strings.ReplaceAll(name, "/", "%2F")
	var short struct {
		Modified time.Time `json:"modified"`
	}
	if err := r.getJSON(ctx, doc, "application/vnd.npm.install-v1+json", &short); err != nil {
		return nil, err
	}
	if short.Modified.IsZero() {
		return nil, fmt.Errorf("%s: the registry reports no modification time", name)
	}
	if short.Modified.Before(cutoff) {
		return nil, nil
	}
	var long struct {
		Time map[string]time.Time `json:"time"`
	}
	if err := r.getJSON(ctx, doc, "application/json", &long); err != nil {
		return nil, err
	}
	recent := map[string]time.Time{}
	for _, v := range versions {
		at, ok := long.Time[v]
		if !ok {
			return nil, fmt.Errorf("%s@%s: the registry reports no publish time", name, v)
		}
		if at.After(cutoff) {
			recent[v] = at
		}
	}
	return recent, nil
}

// youngNPM returns the npm dependencies published after cutoff.
func (r *registries) youngNPM(ctx context.Context, base string, deps []dep, cutoff, now time.Time) ([]finding, error) {
	byName := map[string][]string{}
	for _, d := range deps {
		byName[d.Name] = append(byName[d.Name], d.Version)
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	recent := parallel(names, func(name string) (map[string]time.Time, error) {
		return r.npmPublished(ctx, base, name, byName[name], cutoff)
	})
	published := map[string]map[string]time.Time{}
	var errs []error
	for i, rec := range recent {
		if rec.err != nil {
			errs = append(errs, rec.err)
		}
		published[names[i]] = rec.value
	}
	var found []finding
	for _, d := range deps {
		if at, ok := published[d.Name][d.Version]; ok {
			found = append(found, finding{dep: d, Detail: fmt.Sprintf("published %s, %s ago",
				at.Format(time.RFC3339), now.Sub(at).Round(time.Hour))})
		}
	}
	return found, errors.Join(errs...)
}

// advisory is the part of an OSV record the override check reads.
type advisory struct {
	ID       string `json:"id"`
	Database struct {
		Severity string `json:"severity"`
	} `json:"database_specific"`
	Affected []struct {
		Package struct {
			Ecosystem string `json:"ecosystem"`
			Name      string `json:"name"`
		} `json:"package"`
		Ranges []struct {
			Events []struct {
				Fixed string `json:"fixed"`
			} `json:"events"`
		} `json:"ranges"`
	} `json:"affected"`
}

// fixedBy reports whether the advisory names the package and is fixed at or
// before the given version.
func (a advisory) fixedBy(o override) bool {
	version, ok := parseSemver(o.Version)
	if !ok {
		return false
	}
	ecosystem, name := o.advisedAs()
	for _, affected := range a.Affected {
		if affected.Package.Ecosystem != ecosystem || !coversPackage(affected.Package.Name, ecosystem, name) {
			continue
		}
		for _, rng := range affected.Ranges {
			for _, event := range rng.Events {
				if fixed, ok := parseSemver(event.Fixed); ok && compareSemver(version, fixed) >= 0 {
					return true
				}
			}
		}
	}
	return false
}

// advisedAs returns the ecosystem and package name an advisory would use for
// the overridden dependency. Advisories know nothing of Terraform: a provider
// and the terraform program are Go modules to them, and the public registry
// takes a provider only from the repository github.com/<namespace>/terraform-provider-<type>.
func (o override) advisedAs() (ecosystem, name string) {
	switch o.Ecosystem {
	case terraformCLIEcosystem:
		return "Go", "github.com/" + o.Name
	case terraformEcosystem:
		namespace, kind, _ := strings.Cut(o.Name, "/")
		return "Go", "github.com/" + namespace + "/terraform-provider-" + kind
	}
	return o.Ecosystem, o.Name
}

// coversPackage matches an advisory's package name with a dependency's. A Go
// advisory names a module or a package inside it; a dependency may name a
// tool's package path, which lies inside the advised module.
func coversPackage(advised, ecosystem, name string) bool {
	if advised == name {
		return true
	}
	return ecosystem == "Go" && (strings.HasPrefix(name, advised+"/") || strings.HasPrefix(advised, name+"/"))
}

// verifyOverride accepts an override only when its advisory, as OSV serves it,
// is a GitHub advisory rated HIGH or CRITICAL that the overridden version fixes.
func (r *registries) verifyOverride(ctx context.Context, base string, o override) error {
	if !strings.HasPrefix(o.Advisory, "GHSA-") {
		return fmt.Errorf("%s is not a GitHub advisory (GHSA-…), the only kind that carries a severity rating", o.Advisory)
	}
	var a advisory
	if err := r.getJSON(ctx, base+"/v1/vulns/"+url.PathEscape(o.Advisory), "application/json", &a); err != nil {
		return err
	}
	if a.ID != o.Advisory {
		return fmt.Errorf("asked for %s, OSV returned %q", o.Advisory, a.ID)
	}
	if s := strings.ToUpper(a.Database.Severity); s != "HIGH" && s != "CRITICAL" {
		return fmt.Errorf("%s is rated %q; only HIGH and CRITICAL lift the cooldown", o.Advisory, a.Database.Severity)
	}
	if !a.fixedBy(o) {
		return fmt.Errorf("%s does not list %s as fixed at or before %s", o.Advisory, o.Name, o.Version)
	}
	return nil
}
