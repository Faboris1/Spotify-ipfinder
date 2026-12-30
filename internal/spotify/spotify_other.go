//go:build !windows

package spotify

import (
	"context"
	"errors"
)

// IsRunning always returns false on non-Windows platforms.
func IsRunning() bool {
	return false
}

// FindExecutable always returns ("", false) on non-Windows platforms.
func FindExecutable() (string, bool) {
	return "", false
}

// Restart returns an unsupported-platform error on non-Windows platforms.
func Restart(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("перезапуск Spotify поддерживается только на Windows")
}
