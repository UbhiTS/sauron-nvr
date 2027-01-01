package recorder

import (
	"os"
	"syscall"
)

func playbackFileID(f *os.File, _ os.FileInfo) (dev, ino, change uint64) {
	var info syscall.ByHandleFileInformation
	if syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info) != nil {
		return 0, 0, 0
	}
	return uint64(info.VolumeSerialNumber), uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow), uint64(info.CreationTime.Nanoseconds())
}
