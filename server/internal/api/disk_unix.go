//go:build !windows

package api

import (
	"syscall"
)

// DiskUsage returns (freeBytes, totalBytes, fsType, error) for path on Unix/Linux/macOS.
func DiskUsage(path string) (uint64, uint64, string, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, "", err
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	free := st.Bavail * bsize
	return free, total, "posix", nil
}
