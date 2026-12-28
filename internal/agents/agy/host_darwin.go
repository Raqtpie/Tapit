package agy

import (
	"errors"
	"path/filepath"
)

func checkHost(root string) error {
	if len(filepath.Join(root, "bridge.sock")) >= 104 {
		return errors.New("Tapit home too long for AGY socket")
	}
	return nil
}
