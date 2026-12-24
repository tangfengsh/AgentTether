package main

import (
	"crypto/x509"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

const (
	wmMove            = 0x0003
	wmEraseBackground = 0x0014
	wmSettingChange   = 0x001A
	wmThemeChanged    = 0x031A
	wmSize            = 0x0005
	wmClose           = 0x0010
	wmDestroy         = 0x0002
	wmTimer           = 0x0113
	wmDPIChanged      = 0x02E0
)

var user32 = windows.NewLazySystemDLL("user32.dll")

type windowClass struct {
	Size, Style uint32
	Proc        uintptr
	ClassExtra  int32
	WindowExtra int32
	Instance    windows.Handle
	Icon        uintptr
	Cursor      uintptr
	Background  uintptr
	Menu        *uint16
	Name        *uint16
	SmallIcon   uintptr
}

type message struct {
	Window  uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Point   struct{ X, Y int32 }
	Private uint32
}

type windowRect struct{ Left, Top, Right, Bottom int32 }

type hubWindow struct {
	switcher         hubSwitcher
	hwnd             uintptr
	voiceToken       string
	icon             uintptr
	origin           string
	startOrigin      string
	pairPath         string
	pair             desktopPair
	appearancePath   string
	appearance       string
	systemAppearance string
	executableFile   os.FileInfo
	update           desktopUpdate
	updateResults    *desktopUpdateRun
	notifications    desktopNotifications
	pinned           *x509.Certificate
	controller       *comObject
	view             *comObject
	check            *os.File
	checkInFlight    bool
	checkDone        bool
	started          time.Time
	err              error
}

func showHub(origin string, pinned *x509.Certificate, check *os.File) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(windows.S_FALSE) {
		return fmt.Errorf("Initialize the desktop window: %w", err)
	}
	defer windows.CoUninitialize()

	localData, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return fmt.Errorf("Find the desktop data folder: %w", err)
	}
	profile := filepath.Join(localData, "AgentTether", "WebView2")
	if check != nil {
		profile, err = os.MkdirTemp("", "agenttether-webview-check-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(profile)
	}
	app := &hubWindow{origin: origin, startOrigin: origin, pinned: pinned, check: check, started: time.Now()}
	if check == nil {
		if exe, err := os.Executable(); err == nil {
			if info, err := os.Stat(exe); err == nil && os.SameFile(info, info) {
				app.executableFile = info
			}
		}
		app.pairPath = filepath.Join(filepath.Dir(profile), "desktop-pair.json")
		app.appearancePath = filepath.Join(filepath.Dir(profile), "appearance")
		app.notifications.path = filepath.Join(filepath.Dir(profile), "desktop-notifications")
		app.notifications.load()
		app.pair = readDesktopPair(app.pairPath, origin)
		if app.pair.ID != "" {
			app.startOrigin = app.pair.launchOrigin()
		}
	}
	app.loadAppearance()
	if err := app.create(); err != nil {
		return err
	}
	if app.pairPath != "" {
		app.initSwitcher()
	}
	app.applyAppearance()
	defer func() {
		app.dismissDesktopNotification()
		if app.controller != nil {
			_ = method(app.controller, controllerClose).call(uintptr(unsafe.Pointer(app.controller)))
		}
		if app.view != nil {
			app.view.Release()
		}
		if app.controller != nil {
			app.controller.Release()
		}
		_, _, _ = user32.NewProc("DestroyWindow").Call(app.hwnd)
	}()
	if check == nil {
		_, _, _ = user32.NewProc("ShowWindow").Call(app.hwnd, windows.SW_SHOWMAXIMIZED)
	}
	if check != nil {
		maximized, _, _ := user32.NewProc("IsZoomed").Call(app.hwnd)
		if maximized == 0 {
			return fmt.Errorf("The desktop window was not created maximized")
		}
		_, _ = fmt.Fprintln(check, "WEBVIEW2_WINDOW_MAXIMIZED true")
		dpiContext, _, _ := user32.NewProc("GetWindowDpiAwarenessContext").Call(app.hwnd)
		const perMonitorV2 = ^uintptr(3)
		aware, _, _ := user32.NewProc("AreDpiAwarenessContextsEqual").Call(dpiContext, perMonitorV2)
		if aware == 0 {
			return fmt.Errorf("The desktop window is not per-monitor DPI aware")
		}
		dpi, _, _ := user32.NewProc("GetDpiForWindow").Call(app.hwnd)
		_, _ = fmt.Fprintf(check, "WEBVIEW2_DPI_PER_MONITOR_V2 true (%d DPI)\n", dpi)
	}
	_, _, _ = user32.NewProc("SetTimer").Call(app.hwnd, 1, 350, 0)
	if os.Getenv("WEBVIEW2_DEFAULT_BACKGROUND_COLOR") == "" {
		rgb := app.windowBackground()
		rgb = (rgb&0xff)<<16 | rgb&0xff00 | (rgb>>16)&0xff
		_ = os.Setenv("WEBVIEW2_DEFAULT_BACKGROUND_COLOR", fmt.Sprintf("FF%06X", rgb))
	}
	if err := webviewloader.CreateCoreWebView2EnvironmentWithOptions(app,
		webviewloader.WithUserDataFolder(profile),
		webviewloader.WithAllowSingleSignOnUsingOSPrimaryAccount(false),
	); err != nil {
		return fmt.Errorf("Open Microsoft WebView2 Runtime: %w", err)
	}
	getMessage := user32.NewProc("GetMessageW")
	translate := user32.NewProc("TranslateMessage")
	dispatch := user32.NewProc("DispatchMessageW")
	var msg message
	for {
		result, _, err := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) == -1 {
			return fmt.Errorf("Read Windows messages: %w", err)
		}
		if result == 0 {
			break
		}
		_, _, _ = translate.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = dispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
	if check != nil && app.err == nil && !app.checkDone {
		return fmt.Errorf("Desktop login check did not complete")
	}
	return app.err
}

func (w *hubWindow) create() error {
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(0x00000002, nil, &instance); err != nil {
		return err
	}
	name, _ := windows.UTF16PtrFromString("AgentTetherDesktop")
	title, _ := windows.UTF16PtrFromString("AgentTether")
	iconName, _ := windows.UTF16PtrFromString("AGENTTETHER")
	icon, _, _ := user32.NewProc("LoadIconW").Call(uintptr(instance), uintptr(unsafe.Pointer(iconName)))
	w.icon = icon
	cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	class := windowClass{
		Size: uint32(unsafe.Sizeof(windowClass{})), Proc: windows.NewCallback(w.windowProc),
		Instance: instance, Icon: icon, SmallIcon: icon, Cursor: cursor, Name: name,
	}
	atom, _, err := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 {
		return fmt.Errorf("Register the desktop window: %w", err)
	}
	const useDefault = 0x80000000
	const overlappedWindow = 0x00CF0000
	const maximize = 0x01000000
	w.hwnd, _, err = user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(title)), overlappedWindow|maximize,
		useDefault, useDefault, useDefault, useDefault, 0, 0, uintptr(instance), 0)
	if w.hwnd == 0 {
		return fmt.Errorf("Create the desktop window: %w", err)
	}
	return nil
}

func (w *hubWindow) windowProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case 0x112: // WM_SYSCOMMAND
		if wParam&0xfff0 == sysShowHubs {
			user32.NewProc("PostMessageW").Call(hwnd, wmShowHubs, 0, 0)
			return 0
		}
	case wmShowHubs:
		w.showHubs()
		return 0
	case 0x2c: // WM_MEASUREITEM
		if len(w.switcher.rows) > 0 && wParam == 0 && lParam != 0 {
			item := (*hubMeasure)(unsafe.Pointer(lParam))
			if item.kind == 1 && item.id > 0 && item.id <= uint32(len(w.switcher.rows)) {
				item.width = uint32(w.switcher.px(420))
				item.height = uint32(w.switcher.rows[item.id-1].height)
				return 1
			}
		}
	case 0x2b: // WM_DRAWITEM
		if len(w.switcher.rows) > 0 && wParam == 0 && lParam != 0 && w.drawHub((*hubDraw)(unsafe.Pointer(lParam))) {
			return 1
		}
	case wmEraseBackground:
		return w.paintBackground(hwnd, wParam)
	case wmSettingChange, wmThemeChanged:
		w.refreshSystemAppearance()
	case wmMove:
		if w.controller != nil {
			_ = method(w.controller, controllerParentMoved).call(uintptr(unsafe.Pointer(w.controller)))
		}
	case wmDPIChanged:
		bounds := (*windowRect)(unsafe.Pointer(lParam))
		const noZOrderOrActivate = 0x0014
		_, _, _ = user32.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(bounds.Left), uintptr(bounds.Top),
			uintptr(bounds.Right-bounds.Left), uintptr(bounds.Bottom-bounds.Top), noZOrderOrActivate)
		return 0
	case wmSize:
		w.resize()
		return 0
	case wmTimer:
		w.pollDesktopUpdate()
		w.pollDesktopNotifications()
		if w.check != nil {
			w.pollLogin()
		}
		if w.view == nil && time.Since(w.started) > 25*time.Second {
			w.finish(fmt.Errorf("Microsoft WebView2 Runtime did not initialize"))
		}
		return 0
	case wmDesktopNotification:
		w.desktopNotificationEvent(wParam, lParam)
		return 0
	case wmClose, wmDestroy:
		_, _, _ = user32.NewProc("PostQuitMessage").Call(0)
		return 0
	}
	result, _, _ := user32.NewProc("DefWindowProcW").Call(hwnd, uintptr(msg), wParam, lParam)
	return result
}

func (w *hubWindow) resize() {
	if w.controller == nil {
		return
	}
	var bounds windowRect
	_, _, _ = user32.NewProc("GetClientRect").Call(w.hwnd, uintptr(unsafe.Pointer(&bounds)))
	if runtime.GOARCH == "arm64" {
		// Windows ARM64 passes the 16-byte RECT in two argument registers.
		pack := func(a, b int32) uintptr { return uintptr(uint64(uint32(a)) | uint64(uint32(b))<<32) }
		_ = method(w.controller, controllerSetBounds).call(uintptr(unsafe.Pointer(w.controller)), pack(bounds.Left, bounds.Top), pack(bounds.Right, bounds.Bottom))
		return
	}
	_ = method(w.controller, controllerSetBounds).call(uintptr(unsafe.Pointer(w.controller)), uintptr(unsafe.Pointer(&bounds)))
}

func (w *hubWindow) finish(err error) {
	w.err = err
	_, _, _ = user32.NewProc("PostMessageW").Call(w.hwnd, wmClose, 0, 0)
}
