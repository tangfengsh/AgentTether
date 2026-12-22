package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"agenttether/internal/desktophubs"
	"golang.org/x/sys/windows"
)

// Keep this list in the native window. A shared site must not be able to
// enumerate other Hub addresses or request a switch on the user's behalf.
type hubSwitcher struct {
	path          string
	menu          uintptr
	recent, shown []string
}

const (
	hubCommand = 0x5000
	clearHubs  = 0x5100
)

func appendMenu(menu, flags, id uintptr, title string) bool {
	text, err := windows.UTF16PtrFromString(strings.ReplaceAll(title, "&", "&&"))
	if err != nil {
		return false
	}
	ok, _, _ := user32.NewProc("AppendMenuW").Call(menu, flags, id, uintptr(unsafe.Pointer(text)))
	return ok != 0
}

func (w *hubWindow) initSwitcher() {
	s := &w.switcher
	s.path = filepath.Join(filepath.Dir(w.pairPath), "desktop-hubs.json")
	data, _ := os.ReadFile(s.path)
	var stored []string
	if json.Unmarshal(data, &stored) != nil {
		stored = nil
	}
	s.recent = desktophubs.List(w.origin, "", stored)
	bar, _, _ := user32.NewProc("CreateMenu").Call()
	if bar == 0 {
		return
	}
	popup, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if popup == 0 || !appendMenu(bar, 0x10, popup, "切换 Hub") {
		if popup != 0 {
			user32.NewProc("DestroyMenu").Call(popup)
		}
		user32.NewProc("DestroyMenu").Call(bar)
		return
	}
	s.menu = popup
	appendMenu(popup, 1, 0, "AgentTether")
	if ok, _, _ := user32.NewProc("SetMenu").Call(w.hwnd, bar); ok == 0 {
		user32.NewProc("DestroyMenu").Call(bar)
		s.menu = 0
	}
}

func (w *hubWindow) rememberOrigin(origin string, clear bool) {
	s := &w.switcher
	if s.path == "" {
		return
	}
	previous := s.recent
	if clear {
		previous = nil
	}
	next := desktophubs.List(w.origin, origin, previous)
	if slices.Equal(next, s.recent) && !clear {
		return
	}
	s.recent = next
	data, _ := json.Marshal(next)
	_ = writeDesktopPreference(s.path, data)
}

func (w *hubWindow) populateSwitcher() {
	s := &w.switcher
	for {
		if ok, _, _ := user32.NewProc("DeleteMenu").Call(s.menu, 0, 0x400); ok == 0 {
			break
		}
	}
	current := ""
	if w.view != nil {
		current = webOrigin(readCOMString(w.view, webviewGetSource))
	}
	// Freeze command indices until the user finishes selecting.
	s.shown = s.recent
	for i, origin := range s.shown {
		label := origin
		if i == 0 {
			label = "启动 Hub · " + label
		}
		var flags uintptr
		if origin == current {
			flags = 8
		}
		appendMenu(s.menu, flags, hubCommand+uintptr(i), label)
	}
	if len(s.shown) > 1 {
		appendMenu(s.menu, 0x800, 0, "")
		appendMenu(s.menu, 0, clearHubs, "清除最近访问记录")
	}
}

func (w *hubWindow) switchCommand(id uintptr) bool {
	if id == clearHubs {
		w.rememberOrigin("", true)
		return true
	}
	if id < hubCommand || id-hubCommand >= uintptr(len(w.switcher.shown)) || w.view == nil {
		return false
	}
	origin := w.switcher.shown[id-hubCommand]
	if origin != webOrigin(readCOMString(w.view, webviewGetSource)) {
		_ = w.navigate(origin + "/?desktop=windows")
	}
	return true
}
