package update

import (
	"fmt"
	"os"
	"time"
)

// replaceFile puts src in place of dst. Windows can't overwrite an executable
// that is running, but it can rename it, so the old one is moved aside. It
// can't be deleted while in use; a later update cleans it up.
func replaceFile(src, dst string) error {
	old := dst + ".old"
	if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
		// Still in use by an MCP server from before the previous update.
		old = fmt.Sprintf("%s.%d.old", dst, time.Now().UnixNano())
	}
	if err := os.Rename(dst, old); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		if undo := os.Rename(old, dst); undo != nil {
			return fmt.Errorf("%w (the previous version is at %s)", err, old)
		}
		return err
	}
	_ = os.Remove(old)
	return nil
}
