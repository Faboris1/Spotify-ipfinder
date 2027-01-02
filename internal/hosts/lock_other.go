//go:build !windows

package hosts

import (
	"path/filepath"
	"sync"
)

var (
	hostsLocksMu sync.Mutex
	hostsLocks   = make(map[string]*sync.Mutex)
)

func hostsLockFor(hostsPath string) *sync.Mutex {
	abs, err := filepath.Abs(hostsPath)
	if err != nil {
		abs = hostsPath
	}
	key := filepath.Clean(abs)
	hostsLocksMu.Lock()
	defer hostsLocksMu.Unlock()
	mu, ok := hostsLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		hostsLocks[key] = mu
	}
	return mu
}

func withHostsLock(hostsPath string, fn func() error) error {
	mu := hostsLockFor(hostsPath)
	mu.Lock()
	defer mu.Unlock()
	return fn()
}
