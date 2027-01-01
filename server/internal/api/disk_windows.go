//go:build windows

package api

import (
	"syscall"
	"unsafe"
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procGetDiskFreeSpaceEx = kernel32.NewProc("GetDiskFreeSpaceExW")
)

// DiskUsage returns (freeBytes, totalBytes, fsType, error) for path on Windows.
func DiskUsage(path string) (uint64, uint64, string, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, "", err
	}
	var freeAvail, totalBytes, totalFree uint64
	r1, _, callErr := procGetDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if r1 == 0 {
		return 0, 0, "", callErr
	}
	return freeAvail, totalBytes, "NTFS", nil
}
