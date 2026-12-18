//go:build !windows

package server

import (
	"slices"
	"strings"
	"testing"
)

func TestSanitizedChildEnvForOpenExternal(t *testing.T) {
	// Non-Linux returns nil (leave default env untouched).
	if got := sanitizedChildEnvForOpenExternal([]string{"APPIMAGE=/tmp/app.AppImage", "LD_LIBRARY_PATH=/tmp/mount/usr/lib"}, "darwin"); got != nil {
		t.Fatalf("expected nil on darwin, got %v", got)
	}

	// Non-AppImage Linux returns nil.
	if got := sanitizedChildEnvForOpenExternal([]string{"LD_LIBRARY_PATH=/opt/custom/lib"}, "linux"); got != nil {
		t.Fatalf("expected nil when not running as AppImage, got %v", got)
	}

	// AppImage with originally unset LD_LIBRARY_PATH strips LD_LIBRARY_PATH and helper vars.
	gotUnset := sanitizedChildEnvForOpenExternal([]string{
		"PATH=/usr/bin",
		"APPIMAGE=/home/user/OpenLapwing.AppImage",
		"LD_LIBRARY_PATH=/tmp/.mount_abc/usr/lib",
		"LAPWING_ORIG_LD_LIBRARY_PATH=",
		"LAPWING_ORIG_LD_LIBRARY_PATH_SET=",
	}, "linux")
	for _, entry := range gotUnset {
		if strings.HasPrefix(entry, "LD_LIBRARY_PATH=") || strings.HasPrefix(entry, "LAPWING_ORIG_LD_LIBRARY_PATH") {
			t.Fatalf("expected LD_LIBRARY_PATH and helper vars stripped, got %v", gotUnset)
		}
	}
	if !slices.Contains(gotUnset, "PATH=/usr/bin") {
		t.Fatalf("expected PATH preserved, got %v", gotUnset)
	}

	// AppImage with originally set LD_LIBRARY_PATH restores original value.
	gotRestored := sanitizedChildEnvForOpenExternal([]string{
		"PATH=/usr/bin",
		"APPIMAGE=/home/user/OpenLapwing.AppImage",
		"LD_LIBRARY_PATH=/tmp/.mount_abc/usr/lib:/opt/host/lib",
		"LAPWING_ORIG_LD_LIBRARY_PATH=/opt/host/lib",
		"LAPWING_ORIG_LD_LIBRARY_PATH_SET=1",
	}, "linux")
	if !slices.Contains(gotRestored, "LD_LIBRARY_PATH=/opt/host/lib") {
		t.Fatalf("expected original LD_LIBRARY_PATH restored, got %v", gotRestored)
	}
	for _, entry := range gotRestored {
		if strings.HasPrefix(entry, "LAPWING_ORIG_LD_LIBRARY_PATH") {
			t.Fatalf("expected helper vars stripped, got %v", gotRestored)
		}
	}
}
