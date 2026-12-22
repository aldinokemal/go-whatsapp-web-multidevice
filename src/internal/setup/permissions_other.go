//go:build !windows

package setup

import "os"

func privateDirectory(_ *os.Root, info os.FileInfo) bool { return info.Mode().Perm()&0077 == 0 }
func privateFile(_ *os.File, info os.FileInfo) bool      { return info.Mode().Perm() == 0600 }

func secureStagingFile(f *os.File) error {
	// A restrictive umask may have cleared owner permissions.
	return f.Chmod(0600)
}
