//go:build windows

package elevate

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
	"golang.org/x/sys/windows"
)

const maxWindowsSIDLen = 184

func isValidWindowsSID(sid string) bool {
	if len(sid) > maxWindowsSIDLen || !strings.HasPrefix(sid, "S-1-") {
		return false
	}
	parts := strings.Split(sid[len("S-1-"):], "-")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 {
			return false
		}
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
	}
	return true
}

func buildHelperDirSDDL(userSID string) (string, error) {
	if !isValidWindowsSID(userSID) {
		return "", fmt.Errorf("invalid Windows SID %q", userSID)
	}
	return "D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;GA;;;" + userSID + ")", nil
}

func currentUserSID() (string, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("GetTokenUser: %w", err)
	}
	if tu == nil || tu.User.Sid == nil {
		return "", errors.New("token user SID is nil")
	}
	return tu.User.Sid.String(), nil
}

func restrictHelperDir(dir string) error {
	sid, err := currentUserSID()
	if err != nil {
		return fmt.Errorf("resolve current user SID: %w", err)
	}
	sddl, err := buildHelperDirSDDL(sid)
	if err != nil {
		return fmt.Errorf("build helper dir SDDL: %w", err)
	}
	return winutil.ApplyProtectedSDDL(dir, sddl)
}
