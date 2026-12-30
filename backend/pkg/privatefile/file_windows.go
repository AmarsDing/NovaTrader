package privatefile

import (
	"golang.org/x/sys/windows"
	"strings"
)

func policy() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
}
func Restrict(path string) error {
	sd, err := policy()
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}
func Protected(path string) bool {
	want, err := policy()
	if err != nil {
		return false
	}
	got, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	// NTFS 可保留 AI（已经处理继承）位。仍要求 P 保护位且唯一 ACE 精确匹配当前用户。
	return err == nil && strings.Replace(got.String(), "D:PAI(", "D:P(", 1) == want.String()
}
