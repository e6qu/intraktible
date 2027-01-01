// SPDX-License-Identifier: AGPL-3.0-or-later

package eventlog_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/secretbox"
)

// everyLog opens each backend empty. The file log is opened with segments small
// enough that the events below span compressed, sealed, and active segments, which
// are three different ways of reading a page.
func everyLog(t *testing.T) map[string]func(t *testing.T) eventlog.Log {
	t.Helper()
	logs := map[string]func(t *testing.T) eventlog.Log{
		"memory": func(*testing.T) eventlog.Log { return eventlog.NewMemory() },
		"sqlite": func(t *testing.T) eventlog.Log {
			l, err := eventlog.OpenSQLiteLog(t.TempDir(), 10*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			return l
		},
		"file": func(t *testing.T) eventlog.Log {
			l, err := eventlog.OpenWALSized(t.TempDir(), 2000, 2)
			if err != nil {
				t.Fatal(err)
			}
			return l
		},
		"nats": func(t *testing.T) eventlog.Log {
			l, err := eventlog.OpenNATSLog(runNATS(t))
			if err != nil {
				t.Fatal(err)
			}
			return l
		},
		"encrypted": func(t *testing.T) eventlog.Log {
			kr, err := secretbox.KeyringFromKeys("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
			if err != nil {
				t.Fatal(err)
			}
			return eventlog.Encrypted(eventlog.NewMemory(), kr)
		},
	}
	if dsn := os.Getenv("INTRAKTIBLE_TEST_POSTGRES"); dsn != "" {
		logs["postgres"] = func(t *testing.T) eventlog.Log {
			ctx := context.Background()
			pool, err := pgxpool.New(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS events`); err != nil {
				t.Fatal(err)
			}
			pool.Close()
			l, err := eventlog.OpenPostgresLog(ctx, dsn, 10*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			return l
		}
	}
	return logs
}

// A walk of the log in pages sees what one read of the whole log sees, on every
// backend, whatever the page size and wherever it starts. The projection runtime
// rebuilds from pages, so a backend that dropped or repeated an event at a page
// boundary would build a read model that differs from the log.
func TestEveryLogReadsTheSameEventsInPages(t *testing.T) {
	for name, open := range everyLog(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			log := open(t)
			defer func() { _ = log.Close() }()

			const events = 257
			for i := 1; i <= events; i++ {
				if _, err := log.Append(ctx, eventlog.Envelope{
					Org: "o", Workspace: "w", Actor: "a", Stream: "s", Type: "evt",
					Time: time.Unix(int64(i), 0).UTC(), Payload: json.RawMessage(fmt.Sprintf(`{"n":%d}`, i)),
				}); err != nil {
					t.Fatal(err)
				}
			}
			whole, err := log.Read(ctx, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(whole) != events {
				t.Fatalf("the log holds %d events, want %d", len(whole), events)
			}

			for _, size := range []int{1, 7, 100, events, events + 50} {
				for _, from := range []uint64{0, 1, 2, 90, events, events + 1} {
					var walked []eventlog.Envelope
					next := from
					for {
						page, err := log.ReadPage(ctx, next, size)
						if err != nil {
							t.Fatalf("a page of %d from %d: %v", size, next, err)
						}
						if len(page) > size {
							t.Fatalf("a page of %d from %d holds %d events", size, next, len(page))
						}
						if len(page) == 0 {
							break
						}
						walked = append(walked, page...)
						next = page[len(page)-1].Seq + 1
					}
					want := whole
					if from > 1 {
						want = whole[min(int(from)-1, len(whole)):]
					}
					if len(walked) != len(want) {
						t.Fatalf("pages of %d from %d walked %d events, want %d", size, from, len(walked), len(want))
					}
					for i := range want {
						if walked[i].Seq != want[i].Seq || string(walked[i].Payload) != string(want[i].Payload) {
							t.Fatalf("pages of %d from %d: event %d is seq %d %s, want seq %d %s",
								size, from, i, walked[i].Seq, walked[i].Payload, want[i].Seq, want[i].Payload)
						}
					}
				}
			}

			seen := 0
			if err := eventlog.Each(ctx, log, 0, func(e eventlog.Envelope) error {
				seen++
				if e.Seq != whole[seen-1].Seq {
					return fmt.Errorf("event %d is seq %d, want %d", seen, e.Seq, whole[seen-1].Seq)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if seen != events {
				t.Fatalf("Each visited %d events, want %d", seen, events)
			}

			// A page with no limit could not end, so it is refused, not read whole.
			if _, err := log.ReadPage(ctx, 0, 0); err == nil {
				t.Fatal("a page of zero events was answered")
			}
		})
	}
}
