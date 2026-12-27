package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"agenttether/internal/desktophubs"
	"golang.org/x/sys/windows"
)

//go:embed hubs.js
var hubsScript string

const wmShowHubs = 0x8000 + 43
const sysShowHubs = 0x6100

type hubSwitcher struct {
	path               string
	directory          desktophubs.Directory
	verifiedPair       bool
	rows               []hubRow
	dpi                int32
	titleFont, urlFont uintptr
}

func (w *hubWindow) initSwitcher() {
	s := &w.switcher
	dir := filepath.Dir(w.pairPath)
	s.path = filepath.Join(dir, "desktop-hubs-v2.json")
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		data, _ = os.ReadFile(filepath.Join(dir, "desktop-hubs.json"))
	}
	s.directory = desktophubs.Load(w.origin, data)
	w.startOrigin = s.startup(w.startOrigin, w.pair)
	// Also reachable via Alt+Space when the last site cannot load.
	menu, _, _ := user32.NewProc("GetSystemMenu").Call(w.hwnd, 0)
	if menu != 0 {
		caption, _ := windows.UTF16PtrFromString("切换到其他 Hub")
		user32.NewProc("AppendMenuW").Call(menu, 0, sysShowHubs, uintptr(unsafe.Pointer(caption)))
	}
}

func (s *hubSwitcher) startup(fallback string, p desktopPair) string {
	last := s.directory.Startup(fallback)
	if p.valid() {
		s.directory.RememberRoutes(p.Home, p.Office)
		client := &http.Client{Timeout: 1600 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		route, verified := p.launchOrigin(client)
		s.verifiedPair = verified
		// Preserve the previous account selection. A member on the other
		// origin may have a completely different set of computers.
		if s.directory.Last == "" || s.directory.Last == p.Management ||
			((last == p.Home || last == p.Office) && s.directory.SameAccount(p.Home, p.Office)) {
			last = route
		}
	}
	return last
}

func (w *hubWindow) hubMessage(source string, data []byte) bool {
	var msg struct {
		Kind string            `json:"kind"`
		Hubs []desktophubs.Hub `json:"hubs"`
	}
	if json.Unmarshal(data, &msg) != nil || (msg.Kind != "desktop-hub-visit" && msg.Kind != "desktop-hub-open") {
		return false
	}
	if w.view == nil || w.switcher.path == "" || source != webOrigin(readCOMString(w.view, webviewGetSource)) {
		return true
	}
	s := &w.switcher
	before, _ := json.Marshal(s.directory)
	s.directory.Visit(source, msg.Hubs)
	s.save(w, before)
	if msg.Kind == "desktop-hub-open" && len(s.rows) == 0 {
		// WebView2 callbacks must return before a modal menu starts pumping messages.
		user32.NewProc("PostMessageW").Call(w.hwnd, wmShowHubs, 0, 0)
	}
	return true
}

func (s *hubSwitcher) save(w *hubWindow, before []byte) {
	after, _ := json.Marshal(s.directory)
	if !bytes.Equal(before, after) {
		if err := writeDesktopPreference(s.path, after); err != nil {
			if before != nil {
				s.directory = desktophubs.Load(w.origin, before)
			}
			text, _ := windows.UTF16PtrFromString(`{"kind":"desktop-hub-save-error"}`)
			_ = method(w.view, webviewPostMessage).call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(text)))
		}
	}
}

// Render the directory outside the web page. Even a shared Hub cannot read
// another Hub's name, address or account, or select it programmatically.
type hubRow struct {
	title, address string
	current        bool
	height         int32
}

var hubGDI = windows.NewLazySystemDLL("gdi32.dll")

func (s *hubSwitcher) px(n int32) int32 { return (n*s.dpi + 48) / 96 }
func (s *hubSwitcher) font(size, weight int32) uintptr {
	face, _ := windows.UTF16PtrFromString("Segoe UI")
	font, _, _ := hubGDI.NewProc("CreateFontW").Call(uintptr(-s.px(size)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	return font
}

func (s *hubSwitcher) text(dc uintptr, r windowRect, row hubRow, measure, dark bool) int32 {
	flags := uintptr(0x800 | 0x10 | 0x2000) // DT_NOPREFIX | DT_WORDBREAK | DT_EDITCONTROL
	if measure {
		flags |= 0x400
	}
	left, top := r.Left+s.px(18), r.Top+s.px(10)
	draw := func(text string, font, color uintptr) {
		old, _, _ := hubGDI.NewProc("SelectObject").Call(dc, font)
		hubGDI.NewProc("SetTextColor").Call(dc, color)
		bounds := windowRect{left, top, r.Right - s.px(16), r.Bottom}
		value, _ := windows.UTF16PtrFromString(text)
		height, _, _ := user32.NewProc("DrawTextW").Call(dc, uintptr(unsafe.Pointer(value)), 0xffffffff, uintptr(unsafe.Pointer(&bounds)), flags)
		hubGDI.NewProc("SelectObject").Call(dc, old)
		top += int32(height)
	}
	title, detail := uintptr(0x242d1b), uintptr(0x606e52)
	if dark {
		title, detail = 0xf4faf6, 0xc7d5be
	}
	if row.current {
		title = 0x546b0b
		if dark {
			title = 0xb6e882
		}
	}
	draw(row.title, s.titleFont, title)
	top += s.px(4)
	// Long hostnames often have no spaces. Offer line breaks without
	// truncating or altering the actual navigation address.
	var address strings.Builder
	for i, r := range []rune(row.address) {
		if i > 0 && i%24 == 0 {
			address.WriteRune('\u200b')
		}
		address.WriteRune(r)
	}
	draw(address.String(), s.urlFont, detail)
	return top - r.Top + s.px(10)
}

func (w *hubWindow) showHubs() {
	s := &w.switcher
	if len(s.rows) > 0 || w.view == nil {
		return
	}
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	dpi, _, _ := user32.NewProc("GetDpiForWindow").Call(w.hwnd)
	s.dpi = int32(dpi)
	s.titleFont, s.urlFont = s.font(15, 600), s.font(13, 400)
	defer deleteBrush.Call(s.titleFont)
	defer deleteBrush.Call(s.urlFont)
	defer func() { s.rows = nil }()
	current := webOrigin(readCOMString(w.view, webviewGetSource))
	dc, _, _ := user32.NewProc("GetDC").Call(w.hwnd)
	p := s.displayPair(w.pair)
	for i, h := range s.directory.Choices(current, p.Home, p.Office, p.Ready) {
		title := h.Name
		if title == "" {
			title = strings.TrimPrefix(h.Origin, "https://")
		}
		if h.Role != "" {
			title += "  ·  " + h.Role
		}
		switch h.Origin {
		case p.Home:
			title += "  ·  主线路"
		case p.Office:
			title += "  ·  备用线路"
		case w.origin:
			title += "  ·  启动入口"
		}
		if current == h.Origin {
			title = "✓  当前 Hub  ·  " + title
		} else {
			title = "进入  ·  " + title
		}
		row := hubRow{title: title, address: h.Origin, current: current == h.Origin}
		row.height = s.text(dc, windowRect{Right: s.px(420)}, row, true, false)
		s.rows = append(s.rows, row)
		user32.NewProc("AppendMenuW").Call(menu, 0x100, uintptr(i+1), uintptr(i+1)) // MF_OWNERDRAW
	}
	user32.NewProc("ReleaseDC").Call(w.hwnd, dc)
	point := struct{ X, Y int32 }{s.px(12), s.px(54)}
	user32.NewProc("ClientToScreen").Call(w.hwnd, uintptr(unsafe.Pointer(&point)))
	id, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x180, uintptr(point.X), uintptr(point.Y), 0, w.hwnd, 0)
	if id > 0 && id <= uintptr(len(s.rows)) && !s.rows[id-1].current {
		origin := s.rows[id-1].address
		if err := w.navigate(origin + "/?desktop=windows"); err == nil {
			s.directory.Last = origin
			s.save(w, nil)
		}
	}
}

func (s *hubSwitcher) displayPair(p desktopPair) desktopPair {
	if s.verifiedPair && s.directory.SameAccount(p.Home, p.Office) {
		return p
	}
	return desktopPair{}
}

// Win32 MEASUREITEMSTRUCT and DRAWITEMSTRUCT for owner-drawn menus.
type hubMeasure struct {
	kind, control, id, width, height uint32
	data                             uintptr
}
type hubDraw struct {
	kind, control, id, action, state uint32
	menu, dc                         uintptr
	rect                             windowRect
	data                             uintptr
}

func (w *hubWindow) drawHub(item *hubDraw) bool {
	s := &w.switcher
	if item.kind != 1 || item.id == 0 || item.id > uint32(len(s.rows)) {
		return false
	}
	row := s.rows[item.id-1]
	dark := w.darkAppearance()
	bg, active, hover := uintptr(0xffffff), uintptr(0xeff7e6), uintptr(0xe5f2d6)
	if dark {
		bg, active, hover = 0x222a20, 0x35472a, 0x415833
	}
	if row.current {
		bg = active
	}
	if item.state&1 != 0 {
		bg = hover
	}
	brush, _, _ := createSolidBrush.Call(bg)
	user32.NewProc("FillRect").Call(item.dc, uintptr(unsafe.Pointer(&item.rect)), brush)
	deleteBrush.Call(brush)
	saved, _, _ := hubGDI.NewProc("SaveDC").Call(item.dc)
	hubGDI.NewProc("SetBkMode").Call(item.dc, 1)
	s.text(item.dc, item.rect, row, false, dark)
	hubGDI.NewProc("RestoreDC").Call(item.dc, saved)
	return true
}
