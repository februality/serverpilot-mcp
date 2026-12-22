//go:build !windows

package update

import "os"

// replaceFile atomically puts src in place of dst. MCP servers already running
// keep the old file open and are unaffected until they restart.
func replaceFile(src, dst string) error { return os.Rename(src, dst) }
