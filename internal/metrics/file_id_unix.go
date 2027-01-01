//go:build !windows

package metrics

import (
	"os"
	"syscall"
)

type unixFileID struct {
	dev uint64
	ino uint64
}

func extractUnixFileID(info os.FileInfo) (unixFileID, bool) {
	if info == nil {
		return unixFileID{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return unixFileID{}, false
	}
	return unixFileID{
		dev: uint64(st.Dev),
		ino: uint64(st.Ino),
	}, true
}
