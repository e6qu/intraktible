// SPDX-License-Identifier: AGPL-3.0-or-later

package projection

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sync"
)

// The build is what a durable store records beside each projector's progress: the
// program that wrote those documents. It is a digest of the running program's own
// file, so any change to any projector, or to anything a projector calls, is a
// different build without anyone having to say so. A version number someone must
// remember to raise is the failure this replaces: the read model a forgotten bump
// leaves behind is wrong and looks fine.
var (
	buildOnce   sync.Once
	buildDigest string
	errBuild    error
)

// thisBuild digests the running program once. Only a durable store asks: a store
// that is rebuilt at every start has no earlier build to compare with.
func thisBuild() (string, error) {
	buildOnce.Do(func() {
		path, err := os.Executable()
		if err != nil {
			errBuild = fmt.Errorf("projection: locate the running program to identify its build: %w", err)
			return
		}
		f, err := os.Open(path) // #nosec G304 G703 -- the running program's own file, as the operating system names it
		if err != nil {
			errBuild = fmt.Errorf("projection: open the running program to identify its build: %w", err)
			return
		}
		defer func() { _ = f.Close() }()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			errBuild = fmt.Errorf("projection: read the running program to identify its build: %w", err)
			return
		}
		// Eight bytes tell builds apart; the whole digest would only lengthen the
		// document every event rewrites.
		buildDigest = hex.EncodeToString(h.Sum(nil)[:8])
	})
	return buildDigest, errBuild
}
