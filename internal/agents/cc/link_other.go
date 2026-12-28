//go:build !unix

package cc

import "os"

func singleLink(os.FileInfo) bool                   { return false }
func fileID(os.FileInfo) string                     { return "" }
func openSource(*os.Root, string) (*os.File, error) { return nil, errInactive }
