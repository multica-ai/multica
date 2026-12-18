package execenv

import (
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func quotaLink(info os.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return !ok || data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

const quotaShare = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func openQuotaMarker(taskDir string) (*os.File, error) {
	path, err := windows.UTF16PtrFromString(taskDir)
	if err != nil {
		return nil, err
	}
	root, err := windows.CreateFile(path, windows.FILE_GENERIC_READ, quotaShare, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(root)
	dir, err := openQuotaChild(root, "workdir", windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(dir)
	h, err := openQuotaChild(dir, quotaHoldMarker, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), quotaHoldMarker), nil
}

// Open one component relative to a pinned, non-reparse directory. Use a
// synchronous handle so LockFileEx cannot queue an asynchronous request.
func openQuotaChild(parent windows.Handle, name string, kind uint32) (windows.Handle, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(parent, &info); err != nil {
		return 0, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return 0, windows.ERROR_INVALID_NAME
	}
	n, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: n, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	err = windows.NtCreateFile(&h, windows.FILE_GENERIC_READ, &attrs, new(windows.IO_STATUS_BLOCK), nil, 0, quotaShare,
		windows.FILE_OPEN, kind|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return h, err
}

func ownsQuotaMarker(f *os.File, _ os.FileInfo) bool {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	return quotaOwnerMatches(windows.Handle(f.Fd()), user.User.Sid)
}

func quotaOwnerMatches(h windows.Handle, uid *windows.SID) bool {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	return err == nil && owner != nil && owner.Equals(uid)
}
