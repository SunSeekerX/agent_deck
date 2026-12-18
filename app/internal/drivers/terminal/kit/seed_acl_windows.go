//go:build windows

package termkit

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32SeedACL                     = windows.NewLazySystemDLL("advapi32.dll")
	procConvertStringSecurityDescriptor = advapi32SeedACL.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procSetNamedSecurityInfoW           = advapi32SeedACL.NewProc("SetNamedSecurityInfoW")
)

const (
	sddlRevision1                 = 1
	seFileObject                  = 1
	daclSecurityInformation       = 0x00000004
	protectedDACLSecurityInfoFlag = 0x80000000
)

// RestrictPathToCurrentUser 将文件或目录的 Windows DACL 收紧为仅当前用户完全控制（禁用父目录继承），
// 防止同机其他非特权账户读取临时命令历史种子文件。纯 Win32 API、零外部子进程。
func RestrictPathToCurrentUser(path string) error {
	if path == "" {
		return nil
	}
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()

	tu, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sidStr := tu.User.Sid.String()
	if sidStr == "" {
		return fmt.Errorf("empty current user SID")
	}

	// D:P(A;OICI;FA;;;<SID>)：受保护 DACL（断开继承），仅授予当前用户完全控制并可向下继承到子文件。
	sddl := fmt.Sprintf("D:P(A;OICI;FA;;;%s)", sidStr)
	sddlPtr, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return err
	}

	var sd *windows.SECURITY_DESCRIPTOR
	r1, _, callErr := procConvertStringSecurityDescriptor.Call(
		uintptr(unsafe.Pointer(sddlPtr)),
		uintptr(sddlRevision1),
		uintptr(unsafe.Pointer(&sd)),
		0,
	)
	if r1 == 0 || sd == nil {
		if callErr != nil && callErr != syscall.Errno(0) {
			return callErr
		}
		return fmt.Errorf("ConvertStringSecurityDescriptorToSecurityDescriptorW failed")
	}
	defer func() {
		_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(sd)))
	}()

	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	ret, _, _ := procSetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		uintptr(seFileObject),
		uintptr(daclSecurityInformation|protectedDACLSecurityInfoFlag),
		0,
		0,
		uintptr(unsafe.Pointer(dacl)),
		0,
	)
	if ret != 0 {
		return syscall.Errno(ret)
	}
	return nil
}
