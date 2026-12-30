//go:build windows

package hosts

import (
	"testing"
)

func TestDecodeWithCodePage_CP866(t *testing.T) {
	t.Parallel()
	// CP866 encoding of "Ошибка"
	cp866 := []byte{0x8E, 0xE8, 0xA8, 0xA1, 0xAA, 0xA0}
	got := decodeWithCodePage(866, cp866)
	want := "Ошибка"
	if got != want {
		t.Errorf("decodeWithCodePage(866, %x) = %q; want %q", cp866, got, want)
	}
	if got := decodeOEM(nil); got != "" {
		t.Errorf("decodeOEM(nil) = %q; want empty", got)
	}
}
