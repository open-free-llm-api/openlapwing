//go:build windows

package metrics

import "os"

type unixFileID struct {
	dev uint64
	ino uint64
}

func extractUnixFileID(_ os.FileInfo) (unixFileID, bool) {
	return unixFileID{}, false
}
