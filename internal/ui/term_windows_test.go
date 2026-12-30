//go:build windows

package ui

import (
	"bytes"
	"testing"
)

func TestInitConsoleAndRestore(t *testing.T) {
	restore := InitConsole()
	if restore == nil {
		t.Fatal("InitConsole returned nil restore func")
	}
	restore()
	restore() // idempotent
}

func TestIsTTYBuffer(t *testing.T) {
	var buf bytes.Buffer
	if IsTTY(&buf) {
		t.Error("IsTTY(&bytes.Buffer{}) = true; want false")
	}
	if IsTTY(nil) {
		t.Error("IsTTY(nil) = true; want false")
	}
}

func TestIsStandaloneConsoleNoPanic(t *testing.T) {
	_ = IsStandaloneConsole()
}
