package recorder

import (
	"os"
	"syscall"
)

func playbackFileID(_ *os.File, st os.FileInfo) (dev, ino, change uint64) {
	if info, ok := st.Sys().(*syscall.Stat_t); ok {
		return uint64(info.Dev), uint64(info.Ino), uint64(info.Ctim.Sec)*1e9 + uint64(info.Ctim.Nsec)
	}
	return 0, 0, 0
}
