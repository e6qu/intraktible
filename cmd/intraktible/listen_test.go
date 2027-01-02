// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"net"
	"strings"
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

func TestServeRefusesARetentionThatIsNotAPositiveDuration(t *testing.T) {
	for _, given := range []string{"soon", "0s", "-1h", "60"} {
		err := serveCmd([]string{"--read-model-retention=" + given})
		if err == nil || !strings.Contains(err.Error(), "--read-model-retention") {
			t.Errorf("serve started with --read-model-retention=%s: %v", given, err)
		}
	}
	t.Setenv("INTRAKTIBLE_READ_MODEL_RETENTION", "an hour")
	if err := serveCmd(nil); err == nil || !strings.Contains(err.Error(), "an hour") {
		t.Errorf("serve started with INTRAKTIBLE_READ_MODEL_RETENTION set to words: %v", err)
	}
}
