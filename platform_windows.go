//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const platformWindows = true

func localConfigDir() (string, error) {
	return os.UserCacheDir() // Windows uses LOCALAPPDATA.
}

var (
	user32        = syscall.NewLazyDLL("user32.dll")
	shell32       = syscall.NewLazyDLL("shell32.dll")
	kernel32      = syscall.NewLazyDLL("kernel32.dll")
	createWindow  = user32.NewProc("CreateWindowExW")
	registerClass = user32.NewProc("RegisterClassW")
	defWindowProc = user32.NewProc("DefWindowProcW")
	postMessage   = user32.NewProc("PostMessageW")
	notifyIcon    = shell32.NewProc("Shell_NotifyIconW")
	trayWindow    atomic.Uintptr
	trayAlerts    = make(chan [2]string, 16)
)

func wide(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }
func ptr(p *uint16) uintptr { return uintptr(unsafe.Pointer(p)) }

func platformError(message string) {
	user32.NewProc("MessageBoxW").Call(0, ptr(wide(message)), ptr(wide("LanMessenger")), 0x10)
}

func openTarget(target string) error {
	result, _, _ := shell32.NewProc("ShellExecuteW").Call(0, ptr(wide("open")), ptr(wide(target)), 0, 0, 1)
	if result <= 32 {
		return fmt.Errorf("Windows could not open the requested item (%d)", result)
	}
	return nil
}

func validateMediaDir(dir string) error {
	if !filepath.IsAbs(dir) || strings.HasPrefix(dir, `\\`) || len(filepath.VolumeName(dir)) != 2 {
		return errors.New("choose an absolute folder on a local drive")
	}
	// Resolve existing parents to catch junctions that point to remote shares.
	candidate := dir
	for {
		resolved, err := filepath.EvalSymlinks(candidate)
		if err == nil {
			if strings.HasPrefix(resolved, `\\`) || len(filepath.VolumeName(resolved)) != 2 {
				return errors.New("media folder must be on a local drive")
			}
			dir = resolved
			break
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			break
		}
		candidate = parent
	}
	root := filepath.VolumeName(dir) + `\`
	kind, _, _ := kernel32.NewProc("GetDriveTypeW").Call(ptr(wide(root)))
	if kind != 2 && kind != 3 && kind != 6 {
		return errors.New("media folder must be on a local drive")
	}
	return nil
}

func systemCommand(name string, args ...string) *exec.Cmd {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	cmd := exec.Command(filepath.Join(root, "System32", name), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd
}

func setStartup(enabled bool, dir string) error {
	const key = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if enabled {
		command := syscall.EscapeArg(exe) + " --background --data-dir " + syscall.EscapeArg(dir)
		output, err := systemCommand("reg.exe", "add", key, "/v", "LanMessenger", "/t", "REG_SZ", "/d", command, "/f").CombinedOutput()
		if err != nil {
			return fmt.Errorf("could not register Windows startup: %s", strings.TrimSpace(string(output)))
		}
		return nil
	}
	if output, err := systemCommand("reg.exe", "delete", key, "/v", "LanMessenger", "/f").CombinedOutput(); err != nil {
		if systemCommand("reg.exe", "query", key, "/v", "LanMessenger").Run() == nil {
			return fmt.Errorf("could not disable Windows startup: %s", strings.TrimSpace(string(output)))
		}
	}
	return nil
}

type shellExecuteInfo struct {
	Size, Mask                        uint32
	Window                            uintptr
	Verb, File, Parameters, Directory *uint16
	Show                              int32
	Instance                          uintptr
	IDList                            uintptr
	Class                             *uint16
	ClassKey                          uintptr
	HotKey                            uint32
	IconOrMonitor                     uintptr
	Process                           uintptr
}

func addFirewall() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	info := shellExecuteInfo{Mask: 0x40, Verb: wide("runas"), File: wide(exe), Parameters: wide("--firewall-add"), Show: 0}
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, callErr := shell32.NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return fmt.Errorf("firewall permission was not granted: %w", callErr)
	}
	defer kernel32.NewProc("CloseHandle").Call(info.Process)
	wait, _, _ := kernel32.NewProc("WaitForSingleObject").Call(info.Process, 0xffffffff)
	if wait != 0 {
		return errors.New("unable to wait for Windows firewall configuration")
	}
	var code uint32
	ok, _, _ = kernel32.NewProc("GetExitCodeProcess").Call(info.Process, uintptr(unsafe.Pointer(&code)))
	if ok == 0 || code != 0 {
		return errors.New("Windows firewall rules could not be installed")
	}
	return nil
}

func installFirewallRules() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	for _, proto := range []struct {
		name string
		port int
	}{{"TCP", lanTCPPort}, {"UDP", lanUDPPort}} {
		for _, direction := range []string{"in", "out"} {
			name := "LanMessenger " + proto.name + " " + direction
			systemCommand("netsh.exe", "advfirewall", "firewall", "delete", "rule", "name="+name, "program="+exe, "dir="+direction).Run()
			portKind := "localport"
			if direction == "out" {
				portKind = "remoteport"
			}
			output, err := systemCommand("netsh.exe", "advfirewall", "firewall", "add", "rule",
				"name="+name, "dir="+direction, "action=allow", "program="+exe,
				"protocol="+proto.name, fmt.Sprintf("%s=%d", portKind, proto.port),
				"remoteip=localsubnet", "profile=any", "enable=yes").CombinedOutput()
			if err != nil {
				return fmt.Errorf("could not install %s: %s", name, strings.TrimSpace(string(output)))
			}
		}
	}
	return nil
}

const (
	wmDestroy = 0x0002
	wmClose   = 0x0010
	wmTray    = 0x8001
	wmAlert   = 0x8002
	wmOpen    = 0x8003
	wmTheme   = 0x8004
	wmLeftUp  = 0x0202
	wmRightUp = 0x0205
	nimAdd    = 0
	nimModify = 1
	nimDelete = 2
)

type windowClass struct {
	Style                              uint32
	WindowProc                         uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
}

type point struct{ X, Y int32 }
type winMessage struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          point
	Private        uint32
}

type notifyData struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	Title               [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	BalloonIcon         uintptr
}

func copyWide(dst []uint16, text string) {
	text = strings.ReplaceAll(text, "\x00", "")
	chars := syscall.StringToUTF16(text)
	if len(chars) >= len(dst) {
		chars = chars[:len(dst)-1]
	}
	copy(dst, chars)
	dst[len(dst)-1] = 0
}

func platformNotify(title, body string) {
	window := trayWindow.Load()
	if window == 0 {
		return
	}
	select {
	case trayAlerts <- [2]string{title, body}:
		postMessage.Call(window, wmAlert, 0, 0)
	default:
	}
}

func platformThemeChanged() {
	if window := trayWindow.Load(); window != 0 {
		postMessage.Call(window, wmTheme, 0, 0)
	}
}

func showMenu(window uintptr) {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	appendMenu := user32.NewProc("AppendMenuW")
	appendMenu.Call(menu, 0, 1, ptr(wide("Open LanMessenger")))
	appendMenu.Call(menu, 0x800, 0, 0)
	appendMenu.Call(menu, 0, 2, ptr(wide("Exit")))
	var cursor point
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&cursor)))
	user32.NewProc("SetForegroundWindow").Call(window)
	command, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x0102, uintptr(cursor.X), uintptr(cursor.Y), 0, window, 0)
	postMessage.Call(window, 0, 0, 0)
	switch command {
	case 1:
		postMessage.Call(window, wmOpen, 0, 0)
	case 2:
		postMessage.Call(window, wmClose, 0, 0)
	}
}

func openExistingWindow(_ string) bool {
	window, _, _ := user32.NewProc("FindWindowW").Call(ptr(wide("LanMessengerTray")), 0)
	if window == 0 {
		return false
	}
	ok, _, _ := postMessage.Call(window, wmOpen, 0, 0)
	return ok != 0
}

func runTray(address, dir string, background bool, store *Store) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Use physical pixels on the system display so Windows does not bitmap-scale
	// the messenger window and its embedded renderer.
	if dpiAware := user32.NewProc("SetProcessDpiAwarenessContext"); dpiAware.Find() == nil {
		dpiAware.Call(^uintptr(1)) // DPI_AWARENESS_CONTEXT_SYSTEM_AWARE
	}
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	icon, _, _ := user32.NewProc("LoadIconW").Call(0, 32512)
	if png, readErr := assets.ReadFile("web/icon.png"); readErr == nil && len(png) > 0 {
		custom, _, _ := user32.NewProc("CreateIconFromResourceEx").Call(
			uintptr(unsafe.Pointer(&png[0])), uintptr(len(png)), 1, 0x00030000, 32, 32, 0,
		)
		if custom != 0 {
			icon = custom
			defer user32.NewProc("DestroyIcon").Call(custom)
		}
	}
	taskbarCreated, _, _ := user32.NewProc("RegisterWindowMessageW").Call(ptr(wide("TaskbarCreated")))
	desktop := &desktopWindow{address: address, dataDir: dir, icon: icon, instance: instance, store: store}
	var data notifyData
	exitRequested := false
	windowProc := syscall.NewCallback(func(window uintptr, message uint32, wparam, lparam uintptr) uintptr {
		switch message {
		case wmTray:
			switch uint32(lparam) {
			case wmLeftUp:
				postMessage.Call(window, wmOpen, 0, 0)
			case wmRightUp:
				showMenu(window)
			case 0x405: // Notification balloon clicked.
				postMessage.Call(window, wmOpen, 0, 0)
			}
			return 0
		case wmOpen:
			if err := desktop.open(); err != nil {
				platformError(err.Error())
			}
			if exitRequested && !desktop.opening {
				postMessage.Call(window, wmClose, 0, 0)
			}
			return 0
		case wmTheme:
			desktop.applyTheme()
			return 0
		case wmClose:
			if desktop.opening {
				exitRequested = true
				return 0
			}
			user32.NewProc("DestroyWindow").Call(window)
			return 0
		case wmAlert:
			select {
			case alert := <-trayAlerts:
				balloon := data
				balloon.Flags = 0x10
				copyWide(balloon.Title[:], alert[0])
				copyWide(balloon.Info[:], alert[1])
				balloon.InfoFlags = 1
				notifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&balloon)))
			default:
			}
			return 0
		case wmDestroy:
			desktop.close()
			notifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&data)))
			user32.NewProc("PostQuitMessage").Call(0)
			return 0
		}
		if uintptr(message) == taskbarCreated && data.Window != 0 {
			notifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&data)))
			return 0
		}
		returnValue, _, _ := defWindowProc.Call(window, uintptr(message), wparam, lparam)
		return returnValue
	})
	className := wide("LanMessengerTray")
	class := windowClass{WindowProc: windowProc, Instance: instance, Icon: icon, ClassName: className}
	registered, _, err := registerClass.Call(uintptr(unsafe.Pointer(&class)))
	if registered == 0 {
		return fmt.Errorf("could not register tray window: %w", err)
	}
	window, _, err := createWindow.Call(0, ptr(className), ptr(wide("LanMessenger")), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if window == 0 {
		return fmt.Errorf("could not create tray window: %w", err)
	}
	data = notifyData{Size: uint32(unsafe.Sizeof(data)), Window: window, ID: 1, Flags: 7, Callback: wmTray, Icon: icon}
	copyWide(data.Tip[:], "LanMessenger")
	added, _, err := notifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&data)))
	if added == 0 {
		user32.NewProc("DestroyWindow").Call(window)
		return fmt.Errorf("could not create notification area icon: %w", err)
	}
	trayWindow.Store(window)
	defer trayWindow.Store(0)
	if !background {
		postMessage.Call(window, wmOpen, 0, 0)
	}
	var msg winMessage
	for {
		result, _, err := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) == -1 {
			return err
		}
		if result == 0 {
			return nil
		}
		user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
		user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
	}
}
