// SPDX-License-Identifier: AGPL-3.0-or-later

package httpx

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime/debug"
	"strings"
)

const (
	// SourceLicense is the license this program is offered under.
	SourceLicense = "AGPL-3.0-or-later"
	// upstreamRepository is where the unmodified program's source is published.
	upstreamRepository = "https://github.com/e6qu/intraktible"
	// sourceURLEnv names the location of the running build's source. An operator
	// who runs a modified version sets it, because the upstream repository does
	// not hold their changes.
	sourceURLEnv = "INTRAKTIBLE_SOURCE_URL"
)

var gitCommit = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// SourceOffer describes where the source of the running build can be obtained.
type SourceOffer struct {
	Service    string `json:"service"`
	License    string `json:"license"`
	Repository string `json:"repository"`
	// Revision is the commit the build was made from, or "unknown" when the build
	// carries no version-control stamp.
	Revision string `json:"revision"`
	// Modified is true when the build included changes that were not committed,
	// so Revision alone does not identify its source.
	Modified bool `json:"modified"`
	// SourceURL is where to get the source: the operator's stated location, else
	// the upstream repository at Revision, else the upstream repository.
	SourceURL string `json:"source_url"`
}

// Source returns the /source handler: the offer of this program's source to
// everyone who uses it over a network, which the license requires. It is public,
// like /version, and fails at construction when the operator's stated location
// is not a URL a browser can follow.
func Source() (http.HandlerFunc, error) {
	offer, err := sourceOffer(os.Getenv(sourceURLEnv))
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		JSON(w, http.StatusOK, offer)
	}, nil
}

func sourceOffer(configured string) (SourceOffer, error) {
	commit, modified := sourceCommit()
	offer := SourceOffer{
		Service: "intraktible", License: SourceLicense, Repository: upstreamRepository,
		Revision: "unknown", Modified: modified, SourceURL: upstreamRepository,
	}
	if commit != "" {
		offer.Revision = commit
		offer.SourceURL = upstreamRepository + "/tree/" + commit
	}
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return offer, nil
	}
	location, err := url.Parse(configured)
	if err != nil || (location.Scheme != "https" && location.Scheme != "http") || location.Host == "" {
		return SourceOffer{}, fmt.Errorf("%s: %q is not an http(s) URL", sourceURLEnv, configured)
	}
	offer.SourceURL = configured
	return offer, nil
}

// sourceCommit reports the commit the binary was built from and whether the
// build included uncommitted changes. A release build states its commit through
// the linker; any other build carries the toolchain's version-control stamp.
func sourceCommit() (commit string, modified bool) {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				commit = setting.Value
			case "vcs.modified":
				modified = setting.Value == "true"
			}
		}
	}
	if gitCommit.MatchString(releaseRevision) {
		commit, modified = releaseRevision, false
	}
	if !gitCommit.MatchString(commit) {
		return "", modified
	}
	return commit, modified
}
