//go:build !windows

package privatefile

import "os"

func Restrict(path string) error { return os.Chmod(path, 0600) }
func Protected(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0
}
