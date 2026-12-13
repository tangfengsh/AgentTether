package main

import (
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"agenttether/internal/protocol"
	"golang.org/x/sys/windows"
)

const (
	wmDesktopNotification = 0x8000 + 42
	notificationHide      = 0x0400 + 3
	notificationTimeout   = 0x0400 + 4
	notificationClick     = 0x0400 + 5
	maxDesktopWatches     = 16
)

var (
	shellNotifyIcon     = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	getForegroundWindow = user32.NewProc("GetForegroundWindow")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")
	isIconic            = user32.NewProc("IsIconic")
	showWindow          = user32.NewProc("ShowWindow")
)

type notifyIconData struct {
	Size        uint32
	Window      uintptr
	ID          uint32
	Flags       uint32
	Callback    uint32
	Icon        uintptr
	Tip         [128]uint16
	State       uint32
	StateMask   uint32
	Info        [256]uint16
	Timeout     uint32
	Title       [64]uint16
	InfoFlags   uint32
	GUID        windows.GUID
	BalloonIcon uintptr
}

type desktopNotificationRoute struct {
	SessionID  string `json:"sessionId"`
	ApprovalID string `json:"approvalId,omitempty"`
}

func validNotificationSession(id string) bool {
	if len(id) < 3 {
		return false
	}
	switch id[:2] {
	case "t-", "w-":
		return protocol.ValidID(id[2:])
	case "s-":
		key, err := protocol.Decode(id[2:])
		return err == nil && len(key) == 32 && protocol.Encode(key) == id[2:]
	}
	return false
}

type desktopNotificationWatch struct {
	Scope     string `json:"scope"`
	SessionID string `json:"sessionId"`
	SpaceID   string `json:"spaceId,omitempty"`
	Target    string `json:"target,omitempty"`
}

func (watch desktopNotificationWatch) valid() bool {
	scope, err := protocol.Decode(watch.Scope)
	return err == nil && len(scope) == 32 && protocol.Encode(scope) == watch.Scope &&
		validNotificationSession(watch.SessionID) && !strings.HasPrefix(watch.SessionID, "s-") &&
		(watch.SpaceID == "" || protocol.ValidID(watch.SpaceID)) &&
		(watch.Target == "" || validNotificationSession(watch.Target))
}

type desktopNotification struct {
	desktopNotificationRoute
	Body   string `json:"body"`
	origin string
}

type desktopNotificationMessage struct {
	Notification desktopNotification      `json:"notification"`
	Watch        desktopNotificationWatch `json:"watch"`
	Enabled      *bool                    `json:"enabled"`
}

type desktopNotifications struct {
	path     string
	enabled  bool
	watches  []desktopNotificationWatch
	pending  []desktopNotification
	active   desktopNotification
	expires  time.Time
	nextRead time.Time
	nextID   uint32
	activeID uint32
}

func (w *hubWindow) sendNotificationState(failed bool) {
	if w.view == nil || !w.trustsWebOrigin(webOrigin(readCOMString(w.view, webviewGetSource))) {
		return
	}
	w.sendWebMessage(struct {
		Kind    string                     `json:"kind"`
		Enabled bool                       `json:"enabled"`
		Watches []desktopNotificationWatch `json:"watches"`
		Failed  bool                       `json:"failed,omitempty"`
	}{"desktop-notifications-state", w.notifications.enabled, w.notifications.watches, failed})
}

func (w *hubWindow) notificationMessage(kind, source string, message desktopNotificationMessage) {
	n := &w.notifications
	if n.path == "" {
		return
	}
	switch kind {
	case "desktop-notifications-state":
		w.sendNotificationState(false)
	case "desktop-notifications-change":
		if message.Enabled == nil {
			return
		}
		value := "off"
		if *message.Enabled {
			value = "on"
		}
		err := writeDesktopPreference(n.path, []byte(value))
		if err == nil {
			w.applyDesktopNotificationPreference(*message.Enabled)
		}
		w.sendNotificationState(err != nil)
	case "desktop-notifications-watch":
		if !n.enabled || !message.Watch.valid() || slices.Contains(n.watches, message.Watch) {
			return
		}
		if len(n.watches) >= maxDesktopWatches {
			n.watches = n.watches[1:]
		}
		n.watches = append(n.watches, message.Watch)
		w.sendNotificationState(false)
	case "desktop-notifications-finish":
		if !n.enabled || !slices.Contains(n.watches, message.Watch) {
			return
		}
		n.watches = slices.DeleteFunc(n.watches, func(watch desktopNotificationWatch) bool { return watch == message.Watch })
		w.sendNotificationState(false)
		if message.Notification.Body != "" {
			target := message.Watch.Target
			if target == "" {
				target = message.Watch.SessionID
			}
			w.queueDesktopNotification(desktopNotification{desktopNotificationRoute: desktopNotificationRoute{SessionID: target},
				Body: message.Notification.Body, origin: source})
		}
	case "desktop-notifications-show":
		notification := message.Notification
		if !validNotificationSession(notification.SessionID) || !protocol.ValidID(notification.ApprovalID) {
			return
		}
		notification.origin = source
		w.queueDesktopNotification(notification)
	}
}

func (n *desktopNotifications) load() {
	if n.path == "" {
		return
	}
	data, err := os.ReadFile(n.path)
	n.enabled = err == nil && string(data) == "on"
}

func (w *hubWindow) applyDesktopNotificationPreference(enabled bool) {
	n := &w.notifications
	n.enabled = enabled
	if !enabled {
		n.watches = nil
		n.pending = nil
		w.dismissDesktopNotification()
	}
}

func (w *hubWindow) background() bool {
	foreground, _, _ := getForegroundWindow.Call()
	minimized, _, _ := isIconic.Call(w.hwnd)
	return minimized != 0 || foreground != w.hwnd
}

func (w *hubWindow) queueDesktopNotification(notification desktopNotification) {
	n := &w.notifications
	if !n.enabled || !w.background() || notification.Body == "" || len(notification.Body) > 512 ||
		strings.ContainsAny(notification.Body, "\x00\r\n") || len(n.pending) >= 8 {
		return
	}
	n.pending = append(n.pending, notification)
	w.pollDesktopNotifications()
}

func (w *hubWindow) pollDesktopNotifications() {
	n := &w.notifications
	if n.path == "" {
		return
	}
	now := time.Now()
	if !now.Before(n.nextRead) {
		n.nextRead = now.Add(2 * time.Second)
		data, err := os.ReadFile(n.path)
		enabled := err == nil && string(data) == "on"
		if enabled != n.enabled {
			w.applyDesktopNotificationPreference(enabled)
			w.sendNotificationState(false)
		}
	}
	if n.activeID != 0 && !now.Before(n.expires) {
		w.dismissDesktopNotification()
	}
	if len(n.pending) == 0 || n.activeID != 0 {
		return
	}
	if !w.background() {
		n.pending = nil
		return
	}
	notification := n.pending[0]
	n.pending = n.pending[1:]
	n.nextID++
	data := notifyIconData{Size: uint32(unsafe.Sizeof(notifyIconData{})), Window: w.hwnd,
		ID: n.nextID, Flags: 0x01 | 0x02 | 0x04, Icon: w.icon, Callback: wmDesktopNotification}
	copy(data.Tip[:], utf16.Encode([]rune("AgentTether")))
	if result, _, _ := shellNotifyIcon.Call(0, uintptr(unsafe.Pointer(&data))); result == 0 {
		return
	}
	n.activeID = n.nextID
	n.active = notification
	n.expires = time.Now().Add(30 * time.Second)
	data.Flags = 0x10 | 0x40     // NIF_INFO and NIF_REALTIME
	data.InfoFlags = 0x01 | 0x80 // NIIF_INFO and NIIF_RESPECT_QUIET_TIME
	copy(data.Title[:], utf16.Encode([]rune("AgentTether")))
	body := utf16.Encode([]rune(notification.Body))
	if len(body) >= len(data.Info) {
		body = body[:len(data.Info)-1]
		if last := body[len(body)-1]; last >= 0xd800 && last <= 0xdbff {
			body = body[:len(body)-1]
		}
	}
	copy(data.Info[:], body)
	if result, _, _ := shellNotifyIcon.Call(1, uintptr(unsafe.Pointer(&data))); result == 0 {
		w.dismissDesktopNotification()
	}
}

func (w *hubWindow) dismissDesktopNotification() {
	n := &w.notifications
	if n.activeID == 0 {
		return
	}
	data := notifyIconData{Size: uint32(unsafe.Sizeof(notifyIconData{})), Window: w.hwnd, ID: n.activeID}
	n.activeID = 0
	n.active = desktopNotification{}
	_, _, _ = shellNotifyIcon.Call(2, uintptr(unsafe.Pointer(&data)))
}

func (w *hubWindow) desktopNotificationEvent(id, event uintptr) {
	n := &w.notifications
	if n.activeID == 0 || id != uintptr(n.activeID) {
		return
	}
	switch event {
	case notificationHide, notificationTimeout:
		w.dismissDesktopNotification()
	case notificationClick:
		notification := n.active
		n.pending = nil
		w.dismissDesktopNotification()
		if !n.enabled || w.view == nil {
			return
		}
		if minimized, _, _ := isIconic.Call(w.hwnd); minimized != 0 {
			_, _, _ = showWindow.Call(w.hwnd, windows.SW_RESTORE)
		}
		_, _, _ = setForegroundWindow.Call(w.hwnd)
		current := webOrigin(readCOMString(w.view, webviewGetSource))
		if w.trustsWebOrigin(current) {
			w.sendWebMessage(struct {
				Kind string `json:"kind"`
				desktopNotificationRoute
			}{"desktop-notification-open", notification.desktopNotificationRoute})
		} else if w.trustsWebOrigin(notification.origin) {
			query := url.Values{"desktop": {"windows"}, "session": {notification.SessionID}}
			if notification.ApprovalID != "" {
				query.Set("approval", notification.ApprovalID)
			}
			_ = w.navigate(notification.origin + "/?" + query.Encode())
		}
	}
}

func (w *hubWindow) sendWebMessage(data any) {
	if w.view == nil {
		return
	}
	body, err := json.Marshal(data)
	if err != nil {
		return
	}
	message, err := windows.UTF16PtrFromString(string(body))
	if err == nil {
		_ = method(w.view, webviewPostMessage).call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(message)))
	}
}
