//go:build !windows

package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func TestSymlinkRejection_Other(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	realFile := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(realFile, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(realFile, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenRegularFileLimited(link, 1024); !errors.Is(err, winutil.ErrReparsePoint) {
		t.Errorf("OpenRegularFileLimited(symlink) = %v; want ErrReparsePoint", err)
	}
	if err := CheckReplaceTarget(link); !errors.Is(err, winutil.ErrReparsePoint) {
		t.Errorf("CheckReplaceTarget(symlink) = %v; want ErrReparsePoint", err)
	}
	if err := AtomicWriteFile(link, []byte("x"), AtomicWriteOptions{}); !errors.Is(err, winutil.ErrReparsePoint) {
		t.Errorf("AtomicWriteFile(symlink) = %v; want ErrReparsePoint", err)
	}
}
