//go:build windows

package tray

import (
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	uxOrdSetPreferredAppMode  = 135
	uxOrdFlushMenuThemes      = 136
	preferredAppModeAllowDark = 1
	preferredAppModeForceDark = 2
	spiGetClientAreaAnimation = 0x1042
)

var (
	modUxtheme                 = windows.NewLazySystemDLL("uxtheme.dll")
	modNtdll                   = windows.NewLazySystemDLL("ntdll.dll")
	procRtlGetNtVersionNumbers = modNtdll.NewProc("RtlGetNtVersionNumbers")
	procGetProcAddress         = modKernel32.NewProc("GetProcAddress")
	procSystemParametersInf    = modUser32.NewProc("SystemParametersInfoW")
	darkMenusOnce              sync.Once
)

// enableDarkMenus enables immersive dark mode for Win32 popup menus on
// Windows 10 1809+ and Windows 11. Missing DLLs or ordinals are ignored.
func enableDarkMenus() {
	darkMenusOnce.Do(applyDarkMenus)
}

func darkMenuModeForBuild(major, build uint32) (uintptr, bool) {
	if major > 10 || (major == 10 && build >= 18362) {
		return preferredAppModeForceDark, true
	}
	if major == 10 && build >= 17763 {
		return preferredAppModeAllowDark, true
	}
	return 0, false
}

func windowsVersionNumbers() (major, minor, build uint32, ok bool) {
	if procRtlGetNtVersionNumbers.Find() != nil {
		return 0, 0, 0, false
	}
	procRtlGetNtVersionNumbers.Call(
		uintptr(unsafe.Pointer(&major)),
		uintptr(unsafe.Pointer(&minor)),
		uintptr(unsafe.Pointer(&build)),
	)
	return major, minor, build & 0xFFFF, true
}

func applyDarkMenus() {
	major, _, build, ok := windowsVersionNumbers()
	if !ok {
		return
	}
	mode, supported := darkMenuModeForBuild(major, build)
	if !supported {
		return
	}
	if err := modUxtheme.Load(); err != nil {
		return
	}
	handle := modUxtheme.Handle()
	if handle == 0 {
		return
	}
	if setMode := procByOrdinal(handle, uxOrdSetPreferredAppMode); setMode != 0 {
		syscall.SyscallN(setMode, mode)
	}
	if flush := procByOrdinal(handle, uxOrdFlushMenuThemes); flush != 0 {
		syscall.SyscallN(flush)
	}
}

func procByOrdinal(module, ordinal uintptr) uintptr {
	if module == 0 || ordinal == 0 {
		return 0
	}
	addr, _, _ := procGetProcAddress.Call(module, ordinal)
	return addr
}

// isReducedMotion reports whether Windows client-area animations are disabled.
// Defaults to false if the system parameter cannot be queried.
func isReducedMotion() bool {
	var enabled int32 = 1
	ret, _, _ := procSystemParametersInf.Call(
		spiGetClientAreaAnimation,
		0,
		uintptr(unsafe.Pointer(&enabled)),
		0,
	)
	if ret == 0 {
		return false
	}
	return enabled == 0
}
