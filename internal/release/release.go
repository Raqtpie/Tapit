// Package release identifies the installed Tapit components independently.
// Change a plugin version whenever its installed files or template change.
package release

import (
	"errors"
	"strings"

	"golang.org/x/mod/semver"
)

var (
	Version = "0.2.0"
	AGY     = "0.2.0"
	CC      = "0.2.1-rc.3"
)

func Validate(v string) bool {
	return semver.IsValid("v"+v) && strings.Count(strings.SplitN(strings.SplitN(v, "+", 2)[0], "-", 2)[0], ".") == 2
}
func CheckUpgrade(from, to string) error {
	if !Validate(from) || !Validate(to) {
		return errors.New("invalid Tapit component version")
	}
	if semver.Compare("v"+from, "v"+to) > 0 {
		return errors.New("downgrade refused; use a newer Tapit build")
	}
	return nil
}
