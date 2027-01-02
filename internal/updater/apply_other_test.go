//go:build !windows

package updater

import (
	"errors"
	"os"
	"testing"
)

func TestRelaunchUpdatedUnsupported(t *testing.T) {
	if err := RelaunchUpdated("/usr/bin/true", nil); err == nil {
		t.Fatal("expected error on non-Windows platform")
	}
}

func TestIsTransientRenameErrOther(t *testing.T) {
	if !isTransientRenameErr(os.ErrPermission) {
		t.Fatal("expected os.ErrPermission to be transient")
	}
	if isTransientRenameErr(errors.New("permanent")) {
		t.Fatal("expected arbitrary error not to be transient")
	}
}
