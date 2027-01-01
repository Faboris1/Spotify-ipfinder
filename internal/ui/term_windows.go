//go:build windows

package ui

import (
	"io"
	"os"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	utf8CodePage                 = 65001
	enableVirtualTerminalProcess = 0x0004
)

var (
	kernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleOutputCP = kernel32.NewProc("GetConsoleOutputCP")
	procSetConsoleOutputCP = kernel32.NewProc("SetConsoleOutputCP")
	procGetConsoleCP       = kernel32.NewProc("GetConsoleCP")
	procSetConsoleCP       = kernel32.NewProc("SetConsoleCP")
	procGetConsoleMode     = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode     = kernel32.NewProc("SetConsoleMode")
	procGetConsoleProcList = kernel32.NewProc("GetConsoleProcessList")
)

// InitConsole switches console code pages to UTF-8 and enables VT/ANSI output
// on stdout and stderr. The returned restore function is safe to call multiple times.
func InitConsole() func() {
	var restores []func()

	if prev, _, _ := procGetConsoleOutputCP.Call(); prev != 0 && prev != utf8CodePage {
		if r1, _, _ := procSetConsoleOutputCP.Call(uintptr(utf8CodePage)); r1 != 0 {
			restores = append(restores, func() {
				_, _, _ = procSetConsoleOutputCP.Call(prev)
			})
		}
	}
	if prev, _, _ := procGetConsoleCP.Call(); prev != 0 && prev != utf8CodePage {
		if r1, _, _ := procSetConsoleCP.Call(uintptr(utf8CodePage)); r1 != 0 {
			restores = append(restores, func() {
				_, _, _ = procSetConsoleCP.Call(prev)
			})
		}
	}
	if fn := enableVT(os.Stdout); fn != nil {
		restores = append(restores, fn)
	}
	if fn := enableVT(os.Stderr); fn != nil {
		restores = append(restores, fn)
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			for i := len(restores) - 1; i >= 0; i-- {
				restores[i]()
			}
		})
	}
}

func enableVT(f *os.File) func() {
	if f == nil {
		return nil
	}
	h := f.Fd()
	var mode uint32
	r1, _, _ := procGetConsoleMode.Call(h, uintptr(unsafe.Pointer(&mode)))
	runtime.KeepAlive(f)
	if r1 == 0 {
		return nil
	}
	if mode&enableVirtualTerminalProcess != 0 {
		return nil
	}
	next := mode | enableVirtualTerminalProcess
	r1, _, _ = procSetConsoleMode.Call(h, uintptr(next))
	runtime.KeepAlive(f)
	if r1 == 0 {
		return nil
	}
	return func() {
		_, _, _ = procSetConsoleMode.Call(h, uintptr(mode))
		runtime.KeepAlive(f)
	}
}

// IsTTY reports whether w is backed by a Windows console handle.
func IsTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	var mode uint32
	r1, _, _ := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&mode)))
	runtime.KeepAlive(f)
	return r1 != 0
}

// IsStandaloneConsole reports whether the current process is the sole process
// attached to its console (for example, launched directly from Explorer).
func IsStandaloneConsole() bool {
	var pids [2]uint32
	count, _, _ := procGetConsoleProcList.Call(
		uintptr(unsafe.Pointer(&pids[0])),
		uintptr(len(pids)),
	)
	return count == 1
}
