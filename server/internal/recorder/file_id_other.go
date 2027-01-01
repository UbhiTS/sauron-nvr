//go:build !linux && !windows

package recorder

import "os"

// Use the existing per-process cache where a stable file ID is unavailable.
func playbackFileID(_ *os.File, _ os.FileInfo) (dev, ino, change uint64) { return 0, 0, 0 }
