// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

const nodeEcosystem = "Node.js" // the Node.js release a workflow installs

var nodeVersionLine = regexp.MustCompile(`(?m)^\s*node-version:\s*["']?([^\s"'#]+)`)

// findNode returns the Node.js release each workflow installs. It must be an
// exact version: a major version or a range installs the newest on the day.
func findNode(files map[string]string) (releases []dep, unpinned []string) {
	for name, text := range files {
		if !strings.HasPrefix(name, ".github/workflows/") {
			continue
		}
		seen := map[string]bool{}
		for _, m := range nodeVersionLine.FindAllStringSubmatch(text, -1) {
			if seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			if !exactVersion.MatchString(m[1]) {
				unpinned = append(unpinned, "node-version: "+m[1]+" ("+name+")")
				continue
			}
			releases = append(releases, dep{Ecosystem: nodeEcosystem, Name: "node", Version: m[1], Source: name})
		}
	}
	sort.Slice(releases, func(i, j int) bool {
		return releases[i].String()+releases[i].Source < releases[j].String()+releases[j].Source
	})
	sort.Strings(unpinned)
	return releases, unpinned
}

// youngNode returns the Node.js releases published after cutoff. The release
// index gives a date, not a time, so a release counts as published at the end
// of that day: it is never taken for older than it is.
func (r *registries) youngNode(ctx context.Context, dist string, deps []dep, cutoff, now time.Time) ([]finding, error) {
	if len(deps) == 0 {
		return nil, nil
	}
	var index []struct {
		Version string `json:"version"`
		Date    string `json:"date"`
	}
	if err := r.getJSON(ctx, dist+"/index.json", "application/json", &index); err != nil {
		return nil, err
	}
	released := map[string]time.Time{}
	for _, entry := range index {
		day, err := time.Parse(time.DateOnly, entry.Date)
		if err != nil {
			return nil, fmt.Errorf("node %s: release date %q: %w", entry.Version, entry.Date, err)
		}
		released[strings.TrimPrefix(entry.Version, "v")] = day.Add(24 * time.Hour)
	}
	var found []finding
	for _, d := range deps {
		at, ok := released[d.Version]
		if !ok {
			return nil, fmt.Errorf("%s (%s): the release index does not list it", d, d.Source)
		}
		if at.After(cutoff) {
			found = append(found, finding{dep: d, Detail: fmt.Sprintf("released on %s, at most %s ago",
				at.Add(-24*time.Hour).Format(time.DateOnly), now.Sub(at.Add(-24*time.Hour)).Round(time.Hour))})
		}
	}
	return found, nil
}
