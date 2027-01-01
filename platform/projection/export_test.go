// SPDX-License-Identifier: AGPL-3.0-or-later

package projection

import "time"

// KeptAs is where a build keeps a read-model collection, for the tests that look
// at what is left in the store once a build's read models are retired.
func KeptAs(collection, build string) string { return physical(collection, build) }

// RecordOf is the key of a build's record.
func RecordOf(build string) string { return recordPrefix + build }

// Clocked gives a runtime a clock of its own, to stand in for a machine whose
// clock is wrong.
func (r *Runtime) Clocked(now func() time.Time) *Runtime {
	r.configuring("Clocked")
	r.now = now
	return r
}
