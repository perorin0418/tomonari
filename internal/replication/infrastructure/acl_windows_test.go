//go:build windows

package infrastructure

import "golang.org/x/sys/windows"

// fileACLOwnerOnly は、ファイルの DACL が、今の利用者だけの許可 1 つかを返します（試験用）。
func fileACLOwnerOnly(path string) (bool, string, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, "", err
	}
	s := sd.String()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false, "", err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return false, s, err
	}
	if dacl == nil || dacl.AceCount != 1 {
		return false, s, nil
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		return false, s, err
	}
	sid := (*windows.SID)(unsafePointer(&ace.SidStart))
	return sid.Equals(user.User.Sid), s, nil
}
