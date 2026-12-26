package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"github.com/inconshreveable/mousetrap"
	"golang.org/x/sys/windows"
)

func programData() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0); err == nil {
		return p
	}
	return `C:\ProgramData`
}

func systemData() string { return filepath.Join(programData(), "xTUIConsole") }

// Only administrators can create pipes below this prefix, so no other user can
// impersonate a service that is not running.
func systemEndpoint() string { return `\\.\pipe\ProtectedPrefix\Administrators\xtuiconsole` }

func userEndpoint() string {
	name := "user"
	if u, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil {
		name = u.User.Sid.String()
	}
	return `\\.\pipe\xtuiconsole-` + name
}

func installPath() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		p = `C:\Program Files`
	}
	return filepath.Join(p, "xTUIConsole", "xtui.exe")
}

// Elevated reports whether the process holds administrator rights.
func Elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

func ensureDataDir(dir string, system bool) error {
	if !system {
		return os.MkdirAll(dir, 0o700)
	}
	// ProgramData lets every user create files and read them. Create our
	// directory with a private ACL from the start, and do not trust one that
	// somebody else put there.
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	err = windows.CreateDirectory(p, &sa)
	if err == nil || !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	have, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := have.Owner()
	if err != nil {
		return err
	}
	if !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) && !owner.IsWellKnown(windows.WinLocalSystemSid) {
		return fmt.Errorf("%s is not owned by the administrators; check and remove it", dir)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// State queries the service manager with minimal rights, so that it also works
// for ordinary users.
func State() ServiceState {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return NotInstalled
	}
	defer windows.CloseServiceHandle(m)
	name, _ := windows.UTF16PtrFromString(serviceName)
	s, err := windows.OpenService(m, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return NotInstalled
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS
	if windows.QueryServiceStatus(s, &st) == nil && st.CurrentState != windows.SERVICE_STOPPED {
		return Running
	}
	return Stopped
}

type shellExecuteInfo struct {
	size      uint32
	mask      uint32
	hwnd      windows.HWND
	verb      *uint16
	file      *uint16
	params    *uint16
	dir       *uint16
	show      int32
	instApp   windows.Handle
	idList    uintptr
	class     *uint16
	hkeyClass windows.Handle
	hotKey    uint32
	icon      windows.Handle
	hProcess  windows.Handle
}

var shellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// shellRun starts a program through the shell. The verb "runas" makes Windows
// ask for administrator rights. With wait the program runs hidden and its exit
// code is returned; otherwise it gets a console window of its own.
func shellRun(verb, file string, wait bool, args ...string) (code uint32, err error) {
	// The shell may use COM, which is tied to the calling thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = syscall.EscapeArg(a)
	}
	const noCloseProcess, noAsync, noErrorUI = 0x40, 0x100, 0x400
	info := shellExecuteInfo{mask: noCloseProcess | noAsync | noErrorUI, show: windows.SW_SHOWNORMAL}
	if wait {
		info.show = windows.SW_HIDE
	}
	info.size = uint32(unsafe.Sizeof(info))
	for _, f := range []struct {
		dst **uint16
		s   string
	}{{&info.verb, verb}, {&info.file, file}, {&info.params, strings.Join(quoted, " ")}} {
		if *f.dst, err = windows.UTF16PtrFromString(f.s); err != nil {
			return 0, err
		}
	}
	if r, _, err := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return 0, ErrDeclined
		}
		return 0, err
	}
	if info.hProcess == 0 {
		return 0, nil
	}
	defer windows.CloseHandle(info.hProcess)
	if !wait {
		return 0, nil
	}
	if _, err := windows.WaitForSingleObject(info.hProcess, windows.INFINITE); err != nil {
		return 0, err
	}
	err = windows.GetExitCodeProcess(info.hProcess, &code)
	return code, err
}

// RunElevated runs "xtui args..." hidden, as administrator, until it ends.
func RunElevated(args ...string) Elevation {
	return Elevation{Func: func() error {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		code, err := shellRun("runas", self, true, args...)
		if err == nil && code != 0 {
			err = fmt.Errorf("the operation failed (exit code %d); run \"xtui %s\" in an administrator terminal for details", code, strings.Join(args, " "))
		}
		return err
	}}
}

// Reopen starts "xtui args..." as administrator in a new window. It returns
// once the user has agreed; the caller should then quit, which is what the new
// process waits for before touching the service.
func Reopen(args ...string) Elevation {
	return Elevation{Func: func() error {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		_, err = shellRun("runas", self, false, append(args, "--wait-pid", strconv.Itoa(os.Getpid()))...)
		return err
	}}
}

// WaitExit waits until a process has ended, but not forever.
func WaitExit(pid int) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return // already gone
	}
	defer windows.CloseHandle(h)
	_, _ = windows.WaitForSingleObject(h, 30_000)
}

// OwnWindow reports whether the program was double clicked, so that its window
// disappears together with it.
func OwnWindow() bool { return mousetrap.StartedByExplorer() }
