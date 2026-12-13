package main

import (
	"encoding/json"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	dwmSetWindowAttribute = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	createSolidBrush      = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateSolidBrush")
	deleteBrush           = windows.NewLazySystemDLL("gdi32.dll").NewProc("DeleteObject")
)

type desktopAppearance struct {
	Kind       string `json:"kind"`
	Preference string `json:"preference"`
	System     string `json:"system"`
}

func validDesktopAppearance(mode string) bool {
	switch mode {
	case "system", "light", "dark":
		return true
	default:
		return false
	}
}

func desktopSystemAppearance() string {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err == nil {
		defer key.Close()
		if light, _, err := key.GetIntegerValue("AppsUseLightTheme"); err == nil && light == 0 {
			return "dark"
		}
	}
	return "light"
}

func (w *hubWindow) appearanceState() desktopAppearance {
	return desktopAppearance{"desktop-appearance", w.appearance, w.systemAppearance}
}

func (w *hubWindow) loadAppearance() {
	w.systemAppearance = desktopSystemAppearance()
	if w.appearancePath == "" {
		return
	}
	if data, err := os.ReadFile(w.appearancePath); err == nil {
		if mode := strings.TrimSpace(string(data)); validDesktopAppearance(mode) {
			w.appearance = mode
		}
	}
}

func (w *hubWindow) setAppearance(mode string) {
	if !validDesktopAppearance(mode) || mode == w.appearance {
		return
	}
	w.appearance = mode
	if w.appearancePath != "" {
		_ = writeDesktopPreference(w.appearancePath, []byte(mode))
	}
	w.applyAppearance()
	w.sendAppearance()
}

func (w *hubWindow) refreshSystemAppearance() {
	system := desktopSystemAppearance()
	if system == w.systemAppearance {
		return
	}
	w.systemAppearance = system
	w.applyAppearance()
	w.sendAppearance()
}

func (w *hubWindow) sendAppearance() {
	if w.view == nil {
		return
	}
	body, _ := json.Marshal(w.appearanceState())
	message, _ := windows.UTF16PtrFromString(string(body))
	_ = method(w.view, webviewPostMessage).call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(message)))
}

func (w *hubWindow) darkAppearance() bool {
	return w.appearance == "dark" || (w.appearance != "light" && w.systemAppearance == "dark")
}

func (w *hubWindow) windowBackground() uint32 {
	if w.darkAppearance() {
		return 0x00171a13 // COLORREF byte order, RGB #131a17
	}
	return 0x00f2f6f4
}

func (w *hubWindow) paintBackground(hwnd, hdc uintptr) uintptr {
	var bounds windowRect
	if ok, _, _ := user32.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&bounds))); ok == 0 {
		return 0
	}
	brush, _, _ := createSolidBrush.Call(uintptr(w.windowBackground()))
	if brush == 0 {
		return 0
	}
	defer deleteBrush.Call(brush)
	result, _, _ := user32.NewProc("FillRect").Call(hdc, uintptr(unsafe.Pointer(&bounds)), brush)
	return result
}

func (w *hubWindow) applyAppearance() {
	if w.hwnd != 0 && dwmSetWindowAttribute.Find() == nil {
		dark, caption, text := uint32(0), uint32(0x00ffffff), uint32(0x001f2417)
		if w.darkAppearance() {
			dark, caption, text = 1, 0x0020251b, 0x00eef2ea
		}
		for _, attribute := range []struct {
			id    uintptr
			value *uint32
		}{{20, &dark}, {35, &caption}, {36, &text}} {
			_, _, _ = dwmSetWindowAttribute.Call(w.hwnd, attribute.id, uintptr(unsafe.Pointer(attribute.value)), 4)
		}
		_, _, _ = user32.NewProc("InvalidateRect").Call(w.hwnd, 0, 1)
	}
	if w.controller == nil {
		return
	}
	iid, _ := windows.GUIDFromString("{c979903e-d4ca-4228-92eb-47ee3fa96eab}")
	var controller *comObject
	if w.controller.QueryInterface(&iid, &controller) == nil {
		defer controller.Release()
		color := uint32(0xff) | w.windowBackground()<<8 // COREWEBVIEW2_COLOR is A, R, G, B.
		_ = method(controller, controllerSetBackground).call(uintptr(unsafe.Pointer(controller)), uintptr(color))
	}
}
