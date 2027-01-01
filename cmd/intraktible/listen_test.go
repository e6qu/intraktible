// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

func TestRunRejectsOccupiedListenerBeforeStartingWorkers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	// The port is genuinely occupied. Startup must report that bind failure
	// before opening storage, even when the requested storage is unavailable.
	err = run(listener.Addr().String(), t.TempDir(), "all", "all", "", "unavailable", "unavailable", "development", time.Hour)
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("startup returned %v; want the occupied-listener error", err)
	}
}
