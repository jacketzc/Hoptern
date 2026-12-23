package xshell

import (
	"testing"

	"golang.org/x/sys/windows"
)

// Exercise the handle metadata checks even when the account cannot create
// links. TestRejectLinks and TestRejectHardLinks cover actual filesystem opens.
func TestWindowsSourceInfo(t *testing.T) {
	for _, tc := range []struct {
		attributes, links uint32
		want              bool
	}{
		{windows.FILE_ATTRIBUTE_NORMAL, 1, true},
		{windows.FILE_ATTRIBUTE_NORMAL, 2, false},
		{windows.FILE_ATTRIBUTE_DIRECTORY, 2, true},
		{windows.FILE_ATTRIBUTE_REPARSE_POINT, 1, false},
		{windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_REPARSE_POINT, 1, false},
	} {
		info := windows.ByHandleFileInformation{FileAttributes: tc.attributes, NumberOfLinks: tc.links}
		if validSourceInfo(info) != tc.want {
			t.Errorf("unexpected decision for attributes %#x and %d links", tc.attributes, tc.links)
		}
	}
}
