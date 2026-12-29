package creds

import "time"

// lockFile does nothing: only macOS moves the file.
func lockFile(string, time.Duration) (unlock func(), err error) { return func() {}, nil }
