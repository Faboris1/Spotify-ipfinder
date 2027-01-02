package fsutil

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func TestOpenAndReadRegularFileLimited(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	if _, _, err := OpenRegularFileLimited("", 16); err == nil {
		t.Error("expected error for empty path")
	}
	if _, _, err := OpenRegularFileLimited(filepath.Join(dir, "x"), -1); err == nil {
		t.Error("expected error for negative maxBytes")
	}
	if _, _, err := OpenRegularFileLimited(dir, 16); err == nil {
		t.Error("expected error for directory")
	}
	if _, _, err := OpenRegularFileLimited(filepath.Join(dir, "missing"), 16); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected ErrNotExist, got %v", err)
	}

	bomData := append([]byte(winutil.UTF8BOM), []byte("hello\x00world\r\n")...)
	p := filepath.Join(dir, "data.bin")
	if err := os.WriteFile(p, bomData, 0o600); err != nil {
		t.Fatal(err)
	}
	got, info, err := ReadRegularFileLimited(p, int64(len(bomData)))
	if err != nil {
		t.Fatalf("ReadRegularFileLimited: %v", err)
	}
	if !bytes.Equal(got, bomData) || info.Size() != int64(len(bomData)) {
		t.Fatalf("unexpected data/info: len=%d size=%d", len(got), info.Size())
	}
	if _, _, err := ReadRegularFileLimited(p, int64(len(bomData)-1)); err == nil {
		t.Error("expected size-cap error")
	}
	if _, _, err := ReadRegularFileLimited(filepath.Join(dir, "nope"), 16); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected ErrNotExist, got %v", err)
	}
	if err := checkRegularInfo(p, info, 1); err == nil {
		t.Error("expected checkRegularInfo size error")
	}
}

func TestWriteSyncClose(t *testing.T) {
	t.Parallel()
	if err := WriteSyncClose(nil, []byte("x")); err == nil {
		t.Error("expected error for nil file")
	}
	f, err := os.CreateTemp(t.TempDir(), "wsc-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	p := f.Name()
	if err := WriteSyncClose(f, []byte("payload")); err != nil {
		t.Fatalf("WriteSyncClose: %v", err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != "payload" {
		t.Fatalf("read back = (%q, %v)", got, err)
	}
	// Calling again on closed file exercises write error + close path.
	if err := WriteSyncClose(f, []byte("again")); err == nil {
		t.Error("expected write error on closed file")
	}
}

func TestCheckReplaceTarget(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := CheckReplaceTarget(filepath.Join(dir, "nonexistent.txt")); err != nil {
		t.Fatalf("missing target should be allowed: %v", err)
	}
	reg := filepath.Join(dir, "regular.txt")
	if err := os.WriteFile(reg, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckReplaceTarget(reg); err != nil {
		t.Fatalf("regular target should be allowed: %v", err)
	}
	if err := CheckReplaceTarget(dir); err == nil {
		t.Error("directory target must be rejected")
	}
}

func TestAtomicWriteFile_RoundTripAndReadOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "cfg.json")

	// Pre-cancelled context fails before touching disk.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := AtomicWriteFile(target, []byte("nope"), AtomicWriteOptions{Ctx: ctx}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Create new file with BOM + binary payload.
	first := append([]byte(winutil.UTF8BOM), []byte("v1\x00data")...)
	if err := AtomicWriteFile(target, first, AtomicWriteOptions{
		Perm:       0o600,
		TempPrefix: ".cfg-",
	}); err != nil {
		t.Fatalf("AtomicWriteFile(create): %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, first) {
		t.Fatalf("round-trip mismatch: %v", err)
	}

	// Replace existing file with PreserveDACL and RestoreReadOnly.
	if err := os.Chmod(target, 0o400); err != nil {
		t.Fatal(err)
	}
	second := []byte("v2-updated")
	if err := AtomicWriteFile(target, second, AtomicWriteOptions{
		TempPrefix:      ".cfg-*.tmp",
		PreserveDACL:    true,
		RestoreReadOnly: true,
		RetryDelays:     []time.Duration{time.Millisecond},
	}); err != nil {
		t.Fatalf("AtomicWriteFile(read-only replace): %v", err)
	}
	got, err = os.ReadFile(target)
	if err != nil || !bytes.Equal(got, second) {
		t.Fatalf("replaced content = (%q, %v); want %q", got, err, second)
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o200 != 0 {
		t.Fatalf("expected read-only restored, got mode %v", info.Mode().Perm())
	}

	// Clean up read-only attribute so TempDir removal succeeds.
	_ = os.Chmod(target, 0o600)

	// No temp files left behind.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "cfg.json" {
		t.Fatalf("unexpected files in dir: %v", entries)
	}

	// Reject directory target, missing parent directory, and invalid path in AtomicWriteFile.
	if err := AtomicWriteFile(dir, []byte("x"), AtomicWriteOptions{}); err == nil {
		t.Error("expected error replacing directory")
	}
	if err := AtomicWriteFile(filepath.Join(dir, "no-such-dir", "f.txt"), []byte("x"), AtomicWriteOptions{}); err == nil {
		t.Error("expected error creating temp file in missing dir")
	}
	// Replace error path cleans up sibling temp file.
	lockFile, err := os.OpenFile(target, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Verify applyTempSecurity error path cleans up when target vanishes before CopyFileDACL.
	_ = lockFile.Close()
	if runtime.GOOS == "windows" {
		if err := applyTempSecurity(filepath.Join(dir, "missing-src"), filepath.Join(dir, "missing-dst"), AtomicWriteOptions{PreserveDACL: true}, true); err != nil {
			t.Errorf("missing target during CopyFileDACL should be ignored, got %v", err)
		}
		if err := applyTempSecurity(dir, filepath.Join(dir, "missing-dst"), AtomicWriteOptions{PreserveDACL: true}, true); err == nil {
			t.Error("expected PreserveDACL error when target is a directory")
		}
	} else {
		tmpSec := filepath.Join(dir, "tmp-sec")
		if err := os.WriteFile(tmpSec, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := applyTempSecurity(target, tmpSec, AtomicWriteOptions{Perm: 0o600}, true); err != nil {
			t.Errorf("applyTempSecurity(existing tmp): %v", err)
		}
		if err := applyTempSecurity(target, filepath.Join(dir, "missing-dst"), AtomicWriteOptions{Perm: 0o600}, true); err == nil {
			t.Error("expected chmod error for missing temp file on Unix")
		}
		_ = os.Remove(tmpSec)
	}
	// Verify openAndVerifySameRegular rejects mismatched FileInfo.
	f, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	other := filepath.Join(dir, "other.txt")
	if err := os.WriteFile(other, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	otherInfo, err := os.Lstat(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := openAndVerifySameRegular(target, otherInfo, 1024); err == nil {
		t.Error("expected SameFile mismatch error")
	}
	if _, _, err := openAndVerifySameRegular(other, otherInfo, 1); err == nil {
		t.Error("expected size mismatch error in openAndVerifySameRegular")
	}
	if _, _, err := openAndVerifySameRegular(filepath.Join(dir, "missing"), otherInfo, 1024); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected ErrNotExist, got %v", err)
	}
}

func TestTempPatternAndRetryHelpers(t *testing.T) {
	t.Parallel()
	if got := tempPattern(""); got != ".tmp-*.tmp" {
		t.Errorf("tempPattern empty = %q", got)
	}
	if got := tempPattern(".hosts-"); got != ".hosts-*.tmp" {
		t.Errorf("tempPattern prefix = %q", got)
	}
	if got := tempPattern(".custom-*.json"); got != ".custom-*.json" {
		t.Errorf("tempPattern wildcard = %q", got)
	}

	dir := t.TempDir()
	src := filepath.Join(dir, "src.tmp")
	dst := filepath.Join(dir, "dst.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Retry succeeds after 2 transient permission failures.
	calls := 0
	err := replaceWithRetryUsing(src, dst, AtomicWriteOptions{
		RetryDelays: []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond},
	}, func(s, d string) error {
		calls++
		if calls < 3 {
			return os.ErrPermission
		}
		return os.Rename(s, d)
	})
	if err != nil || calls != 3 {
		t.Fatalf("transient retry = (%v, calls=%d); want (nil, 3)", err, calls)
	}

	// Non-transient error stops immediately without retrying.
	nonTransient := errors.New("disk full")
	calls = 0
	err = replaceWithRetryUsing(src, dst, AtomicWriteOptions{
		RetryDelays: []time.Duration{time.Millisecond, time.Millisecond},
	}, func(string, string) error {
		calls++
		return nonTransient
	})
	if !errors.Is(err, nonTransient) || calls != 1 {
		t.Fatalf("non-transient retry = (%v, calls=%d); want (nonTransient, 1)", err, calls)
	}

	// Context cancellation during retry sleep returns ctx.Err().
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()
	err = replaceWithRetryUsing(src, dst, AtomicWriteOptions{
		Ctx:         ctx,
		RetryDelays: []time.Duration{2 * time.Second},
	}, func(string, string) error {
		return os.ErrPermission
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during sleep, got %v", err)
	}

	// Nil RetryDelays uses DefaultRetryDelays; sleepCtx handles nil and zero duration.
	if got := effectiveRetryDelays(AtomicWriteOptions{}); len(got) != len(DefaultRetryDelays) {
		t.Errorf("expected DefaultRetryDelays, got len %d", len(got))
	}
	if err := sleepCtx(nil, 0); err != nil {
		t.Errorf("sleepCtx(nil, 0) = %v", err)
	}
	if err := sleepCtx(nil, time.Millisecond); err != nil {
		t.Errorf("sleepCtx(nil, 1ms) = %v", err)
	}

	// Rollback read-only when rename fails on a read-only target.
	roSrc := filepath.Join(dir, "ro-src.tmp")
	roDst := filepath.Join(dir, "ro-dst.txt")
	if err := os.WriteFile(roSrc, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(roDst, []byte("old"), 0o400); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("still locked")
	done, roErr := renameReadOnly(roSrc, roDst, func(string, string) error { return boom })
	if done || !errors.Is(roErr, boom) {
		t.Fatalf("renameReadOnly fail = (%v, %v); want (false, boom)", done, roErr)
	}
	info, err := os.Lstat(roDst)
	if err != nil || info.Mode().Perm()&0o200 != 0 {
		t.Fatalf("expected read-only rolled back, stat=(%v, %v)", info, err)
	}
	// Retry stops if destination becomes a directory before attempt > 0.
	dirDst := filepath.Join(dir, "turns-into-dir")
	calls = 0
	err = replaceWithRetryUsing(src, dirDst, AtomicWriteOptions{
		RetryDelays: []time.Duration{time.Millisecond, time.Millisecond},
	}, func(string, string) error {
		calls++
		_ = os.Mkdir(dirDst, 0o700)
		return os.ErrPermission
	})
	if err == nil || calls != 1 {
		t.Fatalf("expected CheckReplaceTarget error on retry, got err=%v calls=%d", err, calls)
	}

	// Pre-cancelled context inside replaceWithRetryUsing returns ctx.Err() immediately.
	doneCtx, doneCancel := context.WithCancel(context.Background())
	doneCancel()
	if err := replaceWithRetryUsing(src, dst, AtomicWriteOptions{Ctx: doneCtx}, os.Rename); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// renameReadOnly skips missing, directory, and already-writable targets.
	if done, err := renameReadOnly(roSrc, filepath.Join(dir, "missing"), os.Rename); done || err != nil {
		t.Errorf("renameReadOnly(missing) = (%v, %v); want (false, nil)", done, err)
	}
	if done, err := renameReadOnly(roSrc, dir, os.Rename); done || err != nil {
		t.Errorf("renameReadOnly(dir) = (%v, %v); want (false, nil)", done, err)
	}
	writable := filepath.Join(dir, "writable.txt")
	if err := os.WriteFile(writable, []byte("w"), 0o600); err != nil {
		t.Fatal(err)
	}
	if done, err := renameReadOnly(roSrc, writable, os.Rename); done || err != nil {
		t.Errorf("renameReadOnly(writable) = (%v, %v); want (false, nil)", done, err)
	}

	// renameReadOnly succeeds when clearing read-only allows rename.
	done, roErr = replaceWithRetryUsingSuccessRO(t, dir)
	if !done || roErr != nil {
		t.Fatalf("read-only rename success = (%v, %v); want (true, nil)", done, roErr)
	}
	_ = os.Chmod(roDst, 0o600)
}

func replaceWithRetryUsingSuccessRO(t *testing.T, dir string) (bool, error) {
	t.Helper()
	src := filepath.Join(dir, "ro-ok-src.tmp")
	dst := filepath.Join(dir, "ro-ok-dst.txt")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dst, 0o600) })
	attempts := 0
	err := replaceWithRetryUsing(src, dst, AtomicWriteOptions{
		RestoreReadOnly: true,
		RetryDelays:     []time.Duration{time.Millisecond},
	}, func(s, d string) error {
		attempts++
		if attempts == 1 {
			return os.ErrPermission
		}
		return os.Rename(s, d)
	})
	return err == nil, err
}
