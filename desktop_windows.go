//go:build windows

package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows/registry"
)

const (
	desktopClass   = "LanMessengerDesktop"
	wmDesktopFocus = 0x8010
)

type desktopWindow struct {
	address, dataDir string
	icon, instance   uintptr
	window           uintptr
	view             *edge.Chromium
	registered       bool
	opening          bool
	store            *Store
	themeApplied     bool
	dark             bool
}

type windowRect struct {
	Left, Top, Right, Bottom int32
}

func (d *desktopWindow) open() error {
	if d.opening {
		return nil
	}
	if d.window != 0 {
		d.show()
		return nil
	}
	version, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	if err != nil || version == "" {
		return errors.New("LanMessenger's desktop window requires the Microsoft Edge WebView2 Runtime. Install the runtime locally, then open LanMessenger again.")
	}
	d.opening = true
	defer func() { d.opening = false }()

	if !d.registered {
		procedure := syscall.NewCallback(d.windowProc)
		cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
		background, _, _ := user32.NewProc("GetSysColorBrush").Call(5)
		class := windowClass{
			WindowProc: procedure, Instance: d.instance, Icon: d.icon,
			Cursor: cursor, Background: background, ClassName: wide(desktopClass),
		}
		registered, _, callErr := registerClass.Call(uintptr(unsafe.Pointer(&class)))
		if registered == 0 {
			return fmt.Errorf("could not register the desktop window: %w", callErr)
		}
		d.registered = true
	}

	x, y, width, height := desktopBounds()
	window, _, err := createWindow.Call(
		0, ptr(wide(desktopClass)), ptr(wide("LanMessenger")), 0x00CF0000|0x02000000,
		uintptr(x), uintptr(y), uintptr(width), uintptr(height), 0, 0, d.instance, 0,
	)
	if window == 0 {
		return fmt.Errorf("could not create LanMessenger's desktop window: %w", err)
	}
	d.window = window
	user32.NewProc("SendMessageW").Call(window, 0x0080, 0, d.icon)
	user32.NewProc("SendMessageW").Call(window, 0x0080, 1, d.icon)

	uiAddress, err := url.Parse(d.address)
	if err != nil {
		d.close()
		return err
	}
	view := edge.NewChromium()
	view.DataPath = filepath.Join(d.dataDir, "WebView2")
	// The renderer can access the local UI, and any HTTP(S) request outside it
	// is routed to the same loopback server, which refuses proxy requests.
	view.AdditionalBrowserArgs = []string{
		"--disable-background-networking",
		"--disable-sync",
		"--disable-component-update",
		"--disable-quic",
		"--proxy-server=http://" + uiAddress.Host,
		"--proxy-bypass-list=<-loopback>;" + uiAddress.Host,
		`--host-resolver-rules="MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"`,
	}
	view.SetGlobalPermission(edge.CoreWebView2PermissionStateDeny)
	view.SetErrorCallback(func(err error) {
		platformError("Unable to initialize the desktop interface. " + err.Error())
	})
	view.WebResourceRequestedCallback = func(request *edge.ICoreWebView2WebResourceRequest, args *edge.ICoreWebView2WebResourceRequestedEventArgs) {
		uri, err := request.GetUri()
		if err == nil && isLocalDesktopResource(uri, uiAddress.Host) {
			return
		}
		response, err := view.Environment().CreateWebResourceResponse(nil, 403, "Forbidden", "Content-Type: text/plain\r\n")
		if err != nil {
			platformError("Could not enforce the desktop interface's local network restriction.")
			os.Exit(1)
		}
		defer response.Release()
		if err := args.PutResponse(response); err != nil {
			platformError("Could not enforce the desktop interface's local network restriction.")
			os.Exit(1)
		}
	}
	if !view.Embed(window) {
		d.close()
		return errors.New("could not initialize the desktop interface")
	}
	d.view = view
	view.AddWebResourceRequestedFilter("*", edge.COREWEBVIEW2_WEB_RESOURCE_CONTEXT_ALL)
	settings, err := view.GetSettings()
	if err != nil {
		d.close()
		return err
	}
	defer settings.Release()
	// The document uses normal loopback HTTP APIs and requires no native JS bridge.
	if err = settings.PutIsWebMessageEnabled(false); err != nil {
		d.close()
		return err
	}
	if err = settings.PutAreHostObjectsAllowed(false); err != nil {
		d.close()
		return err
	}
	settings.PutAreDevToolsEnabled(false)
	settings.PutAreDefaultContextMenusEnabled(false)
	settings.PutIsStatusBarEnabled(false)
	settings.PutAreBrowserAcceleratorKeysEnabled(false)
	view.PutIsGeneralAutofillEnabled(false)
	view.PutIsPasswordAutosaveEnabled(false)
	view.PutIsSwipeNavigationEnabled(false)
	d.applyTheme()
	d.resize()
	view.Navigate(d.address)
	d.show()
	return nil
}

func isLocalDesktopResource(resource, host string) bool {
	parsed, err := url.Parse(resource)
	return err == nil && parsed.Scheme == "http" && parsed.Host == host && parsed.User == nil
}

func (d *desktopWindow) show() {
	if d.window == 0 {
		return
	}
	d.applyTheme()
	mode := uintptr(5) // SW_SHOW
	if minimized, _, _ := user32.NewProc("IsIconic").Call(d.window); minimized != 0 {
		mode = 9 // SW_RESTORE
	}
	user32.NewProc("ShowWindow").Call(d.window, mode)
	// CreateProcess may have supplied SW_HIDE for background startup; explicitly
	// show the desktop window when the user opens it from the notification area.
	user32.NewProc("SetWindowPos").Call(d.window, 0, 0, 0, 0, 0, 0x0043)
	user32.NewProc("SetForegroundWindow").Call(d.window)
	if d.view != nil {
		d.view.Show()
		d.resize()
		d.requestFocus()
	}
}

func (d *desktopWindow) requestFocus() {
	if d.window != 0 && d.view != nil {
		postMessage.Call(d.window, wmDesktopFocus, 0, 0)
	}
}

func (d *desktopWindow) restoreFocus() {
	if d.window == 0 || d.view == nil {
		return
	}
	focus, _, _ := user32.NewProc("GetFocus").Call()
	enabled, _, _ := user32.NewProc("IsWindowEnabled").Call(d.window)
	visible, _, _ := user32.NewProc("IsWindowVisible").Call(d.window)
	if focus != d.window || enabled == 0 || visible == 0 {
		return
	}
	// A native file picker or another modal dialog can temporarily prevent the
	// controller from accepting focus. The Chromium.Focus helper calls os.Exit
	// on that error, so use the controller directly and let Windows restore focus.
	if controller := d.view.GetController(); controller != nil {
		_ = controller.MoveFocus(edge.COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC)
	}
}

func (d *desktopWindow) resize() {
	if d.window == 0 || d.view == nil {
		return
	}
	var bounds edge.Rect
	ok, _, _ := user32.NewProc("GetClientRect").Call(d.window, uintptr(unsafe.Pointer(&bounds)))
	if ok == 0 || bounds.Right <= bounds.Left || bounds.Bottom <= bounds.Top {
		return
	}
	// Resizing during minimize, restore, or modal-window transitions is best
	// effort. A rejected bounds update must never terminate the LAN service.
	if controller := d.view.GetController(); controller != nil {
		_ = controller.PutBounds(bounds)
	}
}

func (d *desktopWindow) hide() {
	if d.view != nil {
		d.view.Hide()
	}
	user32.NewProc("ShowWindow").Call(d.window, 0)
}

func (d *desktopWindow) close() {
	if d.view != nil {
		d.view.ShuttingDown()
		d.view.Hide()
		d.view = nil
	}
	if d.window != 0 {
		user32.NewProc("DestroyWindow").Call(d.window)
		d.window = 0
	}
	d.themeApplied = false
}

func (d *desktopWindow) applyTheme() {
	if d.window == 0 || d.view == nil {
		return
	}
	theme := d.store.settings().Theme
	dark := theme == "dark" || (theme == "system" && systemDarkTheme())
	if d.themeApplied && d.dark == dark {
		return
	}
	d.themeApplied, d.dark = true, dark

	var darkMode int32
	background := edge.COREWEBVIEW2_COLOR{A: 255, R: 247, G: 249, B: 246}
	if dark {
		darkMode = 1
		background = edge.COREWEBVIEW2_COLOR{A: 255, R: 19, G: 27, B: 25}
	}
	if controller := d.view.GetController(); controller != nil {
		if controller2 := controller.GetICoreWebView2Controller2(); controller2 != nil {
			// QueryInterface owns a COM reference. Both controller interfaces
			// have the same IUnknown methods at the beginning of their vtables.
			_ = controller2.PutDefaultBackgroundColor(background)
			(*edge.ICoreWebView2Controller)(unsafe.Pointer(controller2)).Release()
		}
	}
	setAttribute := syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	if setAttribute.Find() == nil {
		result, _, _ := setAttribute.Call(d.window, 20, uintptr(unsafe.Pointer(&darkMode)), unsafe.Sizeof(darkMode))
		if result != 0 {
			setAttribute.Call(d.window, 19, uintptr(unsafe.Pointer(&darkMode)), unsafe.Sizeof(darkMode))
		}
	}
}

func systemDarkTheme() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue("AppsUseLightTheme")
	return err == nil && value == 0
}

func (d *desktopWindow) windowProc(window uintptr, message uint32, wparam, lparam uintptr) uintptr {
	switch message {
	case wmClose:
		d.hide()
		return 0
	case 0x0005: // WM_SIZE
		if d.view != nil {
			if wparam == 1 {
				d.view.Hide()
			} else {
				d.resize()
				d.view.Show()
			}
		}
	case 0x0003: // WM_MOVE
		if d.view != nil {
			d.view.NotifyParentWindowPositionChanged()
		}
	case 0x0007: // WM_SETFOCUS
		// Modal dialogs can send WM_SETFOCUS while their close operation is still
		// unwinding. Queue focus restoration onto the normal window message loop.
		d.requestFocus()
	case wmDesktopFocus:
		d.restoreFocus()
		return 0
	case 0x001A, 0x031A: // WM_SETTINGCHANGE, WM_THEMECHANGED
		d.applyTheme()
	}
	result, _, _ := defWindowProc.Call(window, uintptr(message), wparam, lparam)
	return result
}

func desktopBounds() (x, y, width, height int32) {
	var work windowRect
	ok, _, _ := user32.NewProc("SystemParametersInfoW").Call(0x0030, 0, uintptr(unsafe.Pointer(&work)), 0)
	if ok == 0 {
		return 100, 100, 1100, 740
	}
	availableWidth, availableHeight := work.Right-work.Left, work.Bottom-work.Top
	dpi := int32(96)
	if getDPI := user32.NewProc("GetDpiForSystem"); getDPI.Find() == nil {
		if value, _, _ := getDPI.Call(); value != 0 {
			dpi = int32(value)
		}
	}
	width, height = min(1100*dpi/96, availableWidth-30), min(740*dpi/96, availableHeight-30)
	x = work.Left + (availableWidth-width)/2
	y = work.Top + (availableHeight-height)/2
	return x, y, width, height
}
