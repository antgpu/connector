//go:build !windows

package docker

import (
	"os"
	"path/filepath"
)

func replaceIdleRecord(temp, path string) error {
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
