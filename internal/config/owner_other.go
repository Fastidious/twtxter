//go:build !unix

package config

import "os"

// fileOwner is unknown here.
func fileOwner(os.FileInfo) (int, bool) { return 0, false }
