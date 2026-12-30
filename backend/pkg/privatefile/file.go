// Package privatefile creates secrets and backups with process-owner-only access.
package privatefile

import (
	"fmt"
	"os"
)

func WriteNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(path)
		}
	}()
	if err = Restrict(path); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return fmt.Errorf("protect initial secret: %w", err)
	}
	ok = closeErr == nil
	return closeErr
}
