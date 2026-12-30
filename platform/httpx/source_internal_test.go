// SPDX-License-Identifier: AGPL-3.0-or-later

package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func withReleaseRevision(t *testing.T, revision string) {
	t.Helper()
	previous := releaseRevision
	releaseRevision = revision
	t.Cleanup(func() { releaseRevision = previous })
}

func TestSourceOfferPointsAtTheBuildsCommit(t *testing.T) {
	const commit = "38fdf76a1b2c3d4e5f60718293a4b5c6d7e8f901"
	withReleaseRevision(t, commit)
	t.Setenv(sourceURLEnv, "")

	handler, err := Source()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler(w, httptest.NewRequest(http.MethodGet, "/source", http.NoBody))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	var offer SourceOffer
	if err := json.Unmarshal(w.Body.Bytes(), &offer); err != nil {
		t.Fatal(err)
	}
	want := SourceOffer{
		Service: "intraktible", License: "AGPL-3.0-or-later",
		Repository: "https://github.com/e6qu/intraktible", Revision: commit,
		SourceURL: "https://github.com/e6qu/intraktible/tree/" + commit,
	}
	if offer != want {
		t.Fatalf("offer = %+v, want %+v", offer, want)
	}
}

func TestSourceOfferDoesNotInventACommit(t *testing.T) {
	// A test binary carries no version-control stamp, and "dev" is not a commit.
	withReleaseRevision(t, "dev")
	offer, err := sourceOffer("")
	if err != nil {
		t.Fatal(err)
	}
	if offer.Revision != "unknown" || offer.SourceURL != upstreamRepository {
		t.Fatalf("offer = %+v, want an unknown revision at the repository root", offer)
	}
}

func TestSourceOfferUsesTheOperatorsLocation(t *testing.T) {
	withReleaseRevision(t, "38fdf76a1b2c")
	offer, err := sourceOffer(" https://git.example.test/fork/intraktible ")
	if err != nil {
		t.Fatal(err)
	}
	if offer.SourceURL != "https://git.example.test/fork/intraktible" || offer.Revision != "38fdf76a1b2c" {
		t.Fatalf("offer = %+v", offer)
	}
}

func TestSourceRefusesALocationThatIsNotAURL(t *testing.T) {
	for _, bad := range []string{"our gitlab", "ftp://git.example.test/x", "https://", "javascript:alert(1)"} {
		t.Setenv(sourceURLEnv, bad)
		if _, err := Source(); err == nil || !strings.Contains(err.Error(), sourceURLEnv) {
			t.Errorf("%q: err = %v, want a refusal naming %s", bad, err, sourceURLEnv)
		}
	}
}
