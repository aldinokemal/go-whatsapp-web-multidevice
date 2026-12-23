package setup

import (
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func privateDirectory(root *os.Root, _ os.FileInfo) bool {
	f, err := root.Open(".")
	if err != nil {
		return false
	}
	defer f.Close()
	return privateACL(f)
}

func privateFile(f *os.File, _ os.FileInfo) bool { return privateACL(f) }

func secureStagingFile(f *os.File) error {
	// Check the actual inherited permissions before writing any secret.
	if !privateACL(f) {
		return ErrConflict
	}
	return nil
}

func privateACL(f *os.File) bool {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	runtime.KeepAlive(f)
	return err == nil && trustedACL(sd, user.User.Sid)
}

// Fail closed on absent DACLs, unfamiliar ACE types or grants to other
// principals. Do not change permissions on an existing project.
func trustedACL(sd *windows.SECURITY_DESCRIPTOR, user *windows.SID) bool {
	trusted := func(sid *windows.SID) bool {
		return sid != nil && (sid.Equals(user) || sid.IsWellKnown(windows.WinLocalSystemSid) ||
			sid.IsWellKnown(windows.WinBuiltinAdministratorsSid))
	}
	owner, _, err := sd.Owner()
	if err != nil || !trusted(owner) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil {
			return false
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			// The Windows ACE layout embeds the trustee SID at SidStart.
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if !trusted(sid) && !(ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 && sid.IsWellKnown(windows.WinCreatorOwnerSid)) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
