// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

const actionsEcosystem = "GitHub Actions" // as OSV spells it

var (
	// usesLine matches a workflow step or job that runs an action or a reusable
	// workflow from another repository. A local `./path` reference is the
	// repository's own code and does not match.
	usesLine     = regexp.MustCompile(`(?m)^\s*(?:-\s*)?uses:\s*["']?([A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_./-]+)@([^\s"'#]+)["']?[ \t]*(?:#[ \t]*(\S+))?`)
	commitRef    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	releaseLabel = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
)

// findActions returns the actions the given workflow files run. Each must be
// pinned to a full commit and carry the release it was taken from as a trailing
// comment (`uses: owner/repo@<commit> # v1.2.3`); anything else is unpinned,
// because a tag or branch name runs whatever it points at on the day.
func findActions(files map[string]string) (actions []dep, unpinned []string) {
	seen := map[dep]bool{}
	for name, text := range files {
		if !strings.HasPrefix(name, ".github/workflows/") {
			continue
		}
		for _, m := range usesLine.FindAllStringSubmatch(text, -1) {
			if !commitRef.MatchString(m[2]) || !releaseLabel.MatchString(m[3]) {
				unpinned = append(unpinned, m[1]+"@"+m[2]+" ("+name+")")
				continue
			}
			// owner/repo/path names an action in a subdirectory of the repository.
			parts := strings.SplitN(m[1], "/", 3)
			d := dep{Ecosystem: actionsEcosystem, Name: parts[0] + "/" + parts[1], Version: m[3], Commit: m[2], Source: name}
			if !seen[d] {
				seen[d] = true
				actions = append(actions, d)
			}
		}
	}
	sort.Slice(actions, func(i, j int) bool {
		return actions[i].String()+actions[i].Source < actions[j].String()+actions[j].Source
	})
	sort.Strings(unpinned)
	return actions, unpinned
}

// gitObject is the target of a Git reference or of an annotated tag.
type gitObject struct {
	Object struct {
		Type string `json:"type"`
		SHA  string `json:"sha"`
	} `json:"object"`
}

// tagCommit returns the commit a repository's tag points at today.
func (r *registries) tagCommit(ctx context.Context, base, repo, tag string) (string, error) {
	var ref gitObject
	if err := r.getJSON(ctx, base+"/repos/"+repo+"/git/ref/tags/"+tag, "application/vnd.github+json", &ref); err != nil {
		return "", err
	}
	// An annotated tag is its own object; follow it to the commit.
	for hops := 0; ref.Object.Type == "tag"; hops++ {
		if hops == 4 {
			return "", fmt.Errorf("%s tag %s: too many nested tag objects", repo, tag)
		}
		next := gitObject{}
		if err := r.getJSON(ctx, base+"/repos/"+repo+"/git/tags/"+ref.Object.SHA, "application/vnd.github+json", &next); err != nil {
			return "", err
		}
		ref = next
	}
	if ref.Object.Type != "commit" {
		return "", fmt.Errorf("%s tag %s points at a %s, not a commit", repo, tag, ref.Object.Type)
	}
	return ref.Object.SHA, nil
}

// actionPublished returns when the release an action is pinned to was published,
// after confirming that the release's tag points at the pinned commit.
//
// GitHub records the publish time; the repository's owner cannot set it. GitHub
// keeps no public record of a tag being moved afterwards, so the check cannot
// see that — which is why the pin is a commit, not the tag: a tag moved after
// the pin was taken changes nothing that runs, and makes this check fail.
func (r *registries) actionPublished(ctx context.Context, base string, d dep) (time.Time, error) {
	publishedAt, err := r.releasePublished(ctx, base, d.Name, d.Version)
	if err != nil {
		return time.Time{}, err
	}
	commit, err := r.tagCommit(ctx, base, d.Name, d.Version)
	if err != nil {
		return time.Time{}, err
	}
	if commit != d.Commit {
		return time.Time{}, fmt.Errorf("%s (%s): pinned commit %s is not the commit tag %s points at (%s)",
			d.Name, d.Source, d.Commit, d.Version, commit)
	}
	return publishedAt, nil
}

// releasePublished returns when GitHub published a repository's release.
func (r *registries) releasePublished(ctx context.Context, base, repo, tag string) (time.Time, error) {
	var release struct {
		PublishedAt time.Time `json:"published_at"`
		Draft       bool      `json:"draft"`
	}
	if err := r.getJSON(ctx, base+"/repos/"+repo+"/releases/tags/"+tag, "application/vnd.github+json", &release); err != nil {
		return time.Time{}, err
	}
	if release.Draft || release.PublishedAt.IsZero() {
		return time.Time{}, fmt.Errorf("%s: release %s is not published", repo, tag)
	}
	return release.PublishedAt, nil
}

// youngActions returns the actions whose pinned release was published after cutoff.
func (r *registries) youngActions(ctx context.Context, base string, deps []dep, cutoff, now time.Time) ([]finding, error) {
	// The same pin usually appears in several workflows; ask about it once.
	type pin struct{ name, version, commit string }
	first := map[pin]dep{}
	var pins []pin
	for _, d := range deps {
		p := pin{d.Name, d.Version, d.Commit}
		if _, ok := first[p]; !ok {
			first[p] = d
			pins = append(pins, p)
		}
	}
	results := parallel(pins, func(p pin) (time.Time, error) {
		return r.actionPublished(ctx, base, first[p])
	})
	published := map[pin]time.Time{}
	var errs []error
	for i, res := range results {
		if res.err != nil {
			errs = append(errs, res.err)
			continue
		}
		published[pins[i]] = res.value
	}
	if err := errors.Join(errs...); err != nil {
		var status statusError
		if errors.As(err, &status) && (status.code == 403 || status.code == 429) {
			return nil, fmt.Errorf("%w (GitHub limits anonymous API use; set GITHUB_TOKEN)", err)
		}
		return nil, err
	}
	var found []finding
	for _, d := range deps {
		if at := published[pin{d.Name, d.Version, d.Commit}]; at.After(cutoff) {
			found = append(found, finding{dep: d, Detail: fmt.Sprintf("released %s, %s ago",
				at.Format(time.RFC3339), now.Sub(at).Round(time.Hour))})
		}
	}
	return found, nil
}
