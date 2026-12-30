//go:build !windows

package flyout

import "testing"

func TestWindowNoopOther(t *testing.T) {
	w, err := New(0, Callbacks{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if w == nil {
		t.Fatal("New() returned nil window")
	}
	w.Toggle(100, 100)
	w.Show(100, 100)
	w.Refresh()
	w.Hide()
	w.Close()
}
