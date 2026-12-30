//go:build !windows

package elevate

import (
	"testing"
	"time"
)

func TestUnsupportedOnNonWindows(t *testing.T) {
	t.Parallel()
	if err := RelaunchElevated(); err == nil {
		t.Error("expected error from RelaunchElevated")
	}
	if err := RelaunchElevatedWithArgs([]string{"--a"}); err == nil {
		t.Error("expected error from RelaunchElevatedWithArgs")
	}
	if _, err := RunElevatedWait([]string{"--a"}, time.Second); err == nil {
		t.Error("expected error from RunElevatedWait")
	}
}
