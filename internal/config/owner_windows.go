package config

import "golang.org/x/sys/windows"

// ownedByUser says whether the current user owns dir, as git's safe.directory check asks it: the
// owner is the user, or the Administrators group while the user is one of them, which is the
// owner of what an elevated process creates.
func ownedByUser(dir string) bool {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	if owner.Equals(user.User.Sid) {
		return true
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || !owner.Equals(admins) {
		return false
	}
	member, err := windows.Token(0).IsMember(admins)
	return err == nil && member
}
