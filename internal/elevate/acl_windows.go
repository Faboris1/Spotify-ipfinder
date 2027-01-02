//go:build windows

package elevate

import (
	"fmt"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

func buildHelperDirSDDL(userSID string) (string, error) {
	if !winutil.IsValidSID(userSID) {
		return "", fmt.Errorf("invalid Windows SID %q", userSID)
	}
	return "D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;GA;;;" + userSID + ")", nil
}

func restrictHelperDir(dir string) error {
	sid, err := winutil.CurrentUserSID()
	if err != nil {
		return fmt.Errorf("resolve current user SID: %w", err)
	}
	sddl, err := buildHelperDirSDDL(sid)
	if err != nil {
		return fmt.Errorf("build helper dir SDDL: %w", err)
	}
	return winutil.ApplyProtectedSDDL(dir, sddl)
}
