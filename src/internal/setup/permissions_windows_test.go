package setup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestWindowsProjectACL(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	me := user.User.Sid.String()
	dir := t.TempDir()
	setACL := func(name string, shared bool) {
		t.Helper()
		spec := "D:P(A;OICI;FA;;;" + me + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
		if shared {
			spec += "(A;OICI;GR;;;WD)"
		}
		sd, err := windows.SecurityDescriptorFromString(spec)
		require.NoError(t, err)
		acl, _, err := sd.DACL()
		require.NoError(t, err)
		require.NoError(t, windows.SetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil))
	}
	opts := Options{Target: "native", Database: "sqlite"}
	setACL(dir, true)
	_, err = Apply(dir, opts)
	require.ErrorIs(t, err, ErrConflict)
	env := filepath.Join(dir, ".env")
	require.NoFileExists(t, env)
	setACL(dir, false)
	_, err = Apply(dir, opts)
	require.NoError(t, err)
	_, err = Apply(dir, opts)
	require.NoError(t, err)
	// Replace the private fixture with non-secret contents before broadening its ACL.
	require.NoError(t, os.WriteFile(env, []byte("fixture"), 0600))
	setACL(env, true)
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	_, err = readPrivate(root, ".env")
	require.ErrorIs(t, err, ErrConflict)
}
