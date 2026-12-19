package httpapi

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openOutputDirectory(path string) (*os.File, error) {
	return os.Open(path)
}

// Resolve against the verified directory handle. Refuse junctions, symlinks
// and reparse points at any level, including the final component.
func openOutputAt(root *os.File, path string) *os.File {
	name, err := windows.NewNTUnicodeString(path)
	if err != nil {
		return nil
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(root.Fd()), ObjectName: name,
		Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, windows.FILE_GENERIC_READ, &attrs, &status, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		return nil
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(handle, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM) != 0 {
		windows.CloseHandle(handle)
		return nil
	}
	return os.NewFile(uintptr(handle), path)
}
