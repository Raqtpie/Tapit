//go:build !darwin

package agy

import "errors"

func checkHost(string) error {
	return errors.New("AGY integration currently requires macOS")
}
