package hosts

import "github.com/Faboris1/Spotify-ipfinder/internal/winutil"

func resolveSystemDir(getSysDir func() (string, error), systemRoot string) string {
	return winutil.ResolveSystemDir(getSysDir, systemRoot)
}

func windowsHostsPathFromDir(sysDir string) string {
	return winutil.JoinWindowsPath(sysDir, "drivers", "etc", "hosts")
}

func ipconfigPathFromDir(sysDir string) string {
	return winutil.JoinWindowsPath(sysDir, "ipconfig.exe")
}
