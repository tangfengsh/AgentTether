package main

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/url"
	"strconv"
	"time"
	"unsafe"

	"agenttether/internal/protocol"
	"github.com/wailsapp/go-webview2/pkg/combridge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

type controllerCreated interface {
	controllerReady(webviewloader.HRESULT, *comObject)
}

type certificateError interface {
	checkCertificate(*comObject)
}

type newWindowRequested interface {
	openLink(*comObject)
}

type scriptCompleted interface {
	loginResult(webviewloader.HRESULT, *uint16)
}

type webMessageReceived interface {
	rememberPair(*comObject)
}

type startupScriptAdded interface {
	startupReady(webviewloader.HRESULT)
}

func init() {
	combridge.RegisterVTable[combridge.IUnknown, controllerCreated]("{6c4819f3-c9b7-4260-8127-c9f5bde7f68c}",
		func(this uintptr, status webviewloader.HRESULT, controller *comObject) uintptr {
			combridge.Resolve[controllerCreated](this).controllerReady(status, controller)
			return 0
		})
	combridge.RegisterVTable[combridge.IUnknown, certificateError]("{969b3a26-d85e-4795-8199-fef57344da22}",
		func(this uintptr, _ *comObject, args *comObject) uintptr {
			combridge.Resolve[certificateError](this).checkCertificate(args)
			return 0
		})
	combridge.RegisterVTable[combridge.IUnknown, newWindowRequested]("{d4c185fe-c81c-4989-97af-2d3fa7ab5651}",
		func(this uintptr, _ *comObject, args *comObject) uintptr {
			combridge.Resolve[newWindowRequested](this).openLink(args)
			return 0
		})
	combridge.RegisterVTable[combridge.IUnknown, scriptCompleted]("{49511172-cc67-4bca-9923-137112f4c4cc}",
		func(this uintptr, status webviewloader.HRESULT, result *uint16) uintptr {
			combridge.Resolve[scriptCompleted](this).loginResult(status, result)
			return 0
		})
	combridge.RegisterVTable[combridge.IUnknown, webMessageReceived]("{57213f19-00e6-49fa-8e07-898ea01ecbd2}",
		func(this uintptr, _ *comObject, args *comObject) uintptr {
			combridge.Resolve[webMessageReceived](this).rememberPair(args)
			return 0
		})
	combridge.RegisterVTable[combridge.IUnknown, startupScriptAdded]("{b99369f3-9b11-47b5-bc6f-8e7895fcea17}",
		func(this uintptr, status webviewloader.HRESULT, _ *uint16) uintptr {
			combridge.Resolve[startupScriptAdded](this).startupReady(status)
			return 0
		})
}

func (w *hubWindow) EnvironmentCompleted(status webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	if status < 0 || env == nil {
		w.finish(fmt.Errorf("Create Microsoft WebView2 environment: 0x%08x", uint32(status)))
		return 0
	}
	if w.check != nil {
		_, _ = fmt.Fprintln(w.check, "WEBVIEW2_CHECK environment ready")
	}
	controller := combridge.New[controllerCreated](w)
	defer controller.Close()
	if err := method(env, environmentCreateController).call(uintptr(unsafe.Pointer(env)), w.hwnd, controller.Ref()); err != nil {
		w.finish(fmt.Errorf("Create Microsoft WebView2 controller: %w", err))
	}
	return 0
}

func (w *hubWindow) controllerReady(status webviewloader.HRESULT, controller *comObject) {
	if status < 0 || controller == nil {
		w.finish(fmt.Errorf("Create Microsoft WebView2 controller: 0x%08x", uint32(status)))
		return
	}
	controller.AddRef()
	w.controller = controller
	var view *comObject
	if err := method(controller, controllerGetView).call(uintptr(unsafe.Pointer(controller)), uintptr(unsafe.Pointer(&view))); err != nil {
		w.finish(err)
		return
	}
	w.view = view
	w.applyAppearance()
	if w.check != nil {
		_, _ = fmt.Fprintln(w.check, "WEBVIEW2_CHECK controller ready")
	}
	if err := w.configureView(); err != nil {
		w.finish(err)
		return
	}
	w.resize()
	_ = method(w.controller, controllerSetVisible).call(uintptr(unsafe.Pointer(w.controller)), 1)
	startup := combridge.New[startupScriptAdded](w)
	defer startup.Close()
	appearance, _ := json.Marshal(w.appearanceState())
	w.voiceToken = protocol.Token()
	script, _ := windows.UTF16PtrFromString(`if (window === window.top) {
		(` + voiceScript + `)(` + strconv.Quote(w.voiceToken) + `);
		Object.defineProperty(window, "AgentTetherDesktopVersion", {value: ` + strconv.Quote(desktopVersion) + `});
		Object.defineProperty(window, "AgentTetherDesktopNotifications", {value: ` + strconv.FormatBool(w.notifications.path != "") + `});
		document.addEventListener("DOMContentLoaded", () => {
			if (document.title === "AgentTether") window.chrome.webview.postMessage({kind:"desktop-hub-visit"});
		}, {once:true});
		window.AgentTetherShellAppearance = ` + string(appearance) + `;
	}`)
	if err := method(w.view, webviewAddStartupScript).call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(script)), startup.Ref()); err != nil {
		w.finish(fmt.Errorf("Initialize the desktop version bridge: %w", err))
	}
}

func (w *hubWindow) startupReady(status webviewloader.HRESULT) {
	if status < 0 {
		w.finish(fmt.Errorf("Initialize the desktop version bridge: 0x%08x", uint32(status)))
		return
	}
	if err := w.navigate(w.startOrigin + "/?desktop=windows"); err != nil {
		w.finish(fmt.Errorf("Open the Hub: %w", err))
		return
	}
	w.checkDesktopUpdate(false)
}

func (w *hubWindow) configureView() error {
	if w.pinned != nil {
		iid, _ := windows.GUIDFromString("{6daa4f10-4a90-4753-8898-77c5df534165}")
		var v14 *comObject
		if err := w.view.QueryInterface(&iid, &v14); err != nil {
			return fmt.Errorf("Update Microsoft WebView2 Runtime to connect to this private Hub: %w", err)
		}
		defer v14.Release()
		handler := combridge.New[certificateError](w)
		defer handler.Close()
		var token int64
		if err := method(v14, webviewAddCertificateError).call(uintptr(unsafe.Pointer(v14)), handler.Ref(), uintptr(unsafe.Pointer(&token))); err != nil {
			return fmt.Errorf("Configure private Hub certificate validation: %w", err)
		}
	}
	popup := combridge.New[newWindowRequested](w)
	defer popup.Close()
	var token int64
	if err := method(w.view, webviewAddNewWindow).call(uintptr(unsafe.Pointer(w.view)), popup.Ref(), uintptr(unsafe.Pointer(&token))); err != nil {
		return fmt.Errorf("Configure Hub links: %w", err)
	}
	if w.pairPath != "" {
		message := combridge.New[webMessageReceived](w)
		defer message.Close()
		if err := method(w.view, webviewAddWebMessage).call(uintptr(unsafe.Pointer(w.view)), message.Ref(), uintptr(unsafe.Pointer(&token))); err != nil {
			return fmt.Errorf("Configure desktop Hub selection: %w", err)
		}
	}
	return nil
}

func (w *hubWindow) trustsWebOrigin(source string) bool {
	return source != "" && (source == w.origin || source == w.pair.Home || source == w.pair.Office)
}

func (w *hubWindow) rememberPair(args *comObject) {
	source := webOrigin(readCOMString(args, webMessageSource))
	if source == "" {
		return
	}
	var message struct {
		desktopPair
		desktopNotificationMessage
		Kind       string `json:"kind"`
		Token      string `json:"token"`
		Preference string `json:"preference"`
	}
	if json.Unmarshal([]byte(readCOMString(args, webMessageJSON)), &message) != nil {
		return
	}
	// Unpaired sites can only record their own top-level HTTPS origin.
	if message.Kind == "desktop-hub-visit" && w.view != nil && source == webOrigin(readCOMString(w.view, webviewGetSource)) {
		w.rememberOrigin(source, false)
		return
	}
	if !w.trustsWebOrigin(source) {
		return
	}
	switch message.Kind {
	case "desktop-voice":
		if w.voiceToken != "" && message.Token == w.voiceToken {
			w.startVoiceTyping()
		}
		return
	case "desktop-notifications-state", "desktop-notifications-change", "desktop-notifications-watch", "desktop-notifications-finish", "desktop-notifications-show":
		w.notificationMessage(message.Kind, source, message.desktopNotificationMessage)
		return
	case "desktop-appearance-state":
		w.sendAppearance()
		return
	case "desktop-appearance-change":
		w.setAppearance(message.Preference)
		return
	case "desktop-update-state":
		w.sendDesktopUpdate()
		return
	case "desktop-check-update":
		w.checkDesktopUpdate(false)
		return
	case "desktop-install-update":
		if w.update.Status == "available" || (w.update.Status == "failed" && w.update.Latest != "") {
			w.checkDesktopUpdate(true)
		}
		return
	}
	message.Management = w.origin
	message.Ready = w.pair.Ready
	if message.Kind == "pair" && source == w.origin && message.desktopPair.valid() {
		message.Ready = ""
		w.pair = message.desktopPair
	} else if message.Kind == "ready" && (source == w.pair.Home || source == w.pair.Office) && message.desktopPair == w.pair {
		w.pair.Ready = source
		_ = writeDesktopPair(w.pairPath, w.pair)
	}
}

func (w *hubWindow) checkCertificate(args *comObject) {
	var status int32
	if err := method(args, certificateErrorGetStatus).call(uintptr(unsafe.Pointer(args)), uintptr(unsafe.Pointer(&status))); err != nil || status != certStatusInvalid {
		return
	}
	if webOrigin(readCOMString(args, certificateErrorGetURI)) != w.origin {
		return
	}
	var certificate *comObject
	if err := method(args, certificateErrorGetCertificate).call(uintptr(unsafe.Pointer(args)), uintptr(unsafe.Pointer(&certificate))); err != nil || certificate == nil {
		return
	}
	defer certificate.Release()
	presented, _ := pem.Decode([]byte(readCOMString(certificate, certificateToPEM)))
	if presented == nil || !bytes.Equal(presented.Bytes, w.pinned.Raw) || time.Now().After(w.pinned.NotAfter) {
		return
	}
	_ = method(args, certificateErrorSetAction).call(uintptr(unsafe.Pointer(args)), certAlwaysAllow)
	if w.check != nil {
		_, _ = fmt.Fprintln(w.check, "WEBVIEW2_CHECK matched Hub certificate")
	}
}

func (w *hubWindow) navigate(address string) error {
	text, err := windows.UTF16PtrFromString(address)
	if err != nil {
		return err
	}
	return method(w.view, webviewNavigate).call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(text)))
}

func (w *hubWindow) openLink(args *comObject) {
	_ = method(args, newWindowSetHandled).call(uintptr(unsafe.Pointer(args)), 1)
	var initiated int32
	if err := method(args, newWindowGetIsUserInitiated).call(uintptr(unsafe.Pointer(args)), uintptr(unsafe.Pointer(&initiated))); err != nil || initiated == 0 {
		return
	}
	address := readCOMString(args, newWindowGetURI)
	origin := webOrigin(address)
	if origin == w.origin || (origin != "" && (origin == w.pair.Home || origin == w.pair.Office)) {
		_ = w.navigate(address)
		return
	}
	if origin != "" {
		target, err := windows.UTF16PtrFromString(address)
		if err == nil {
			_ = windows.ShellExecute(windows.Handle(w.hwnd), nil, target, nil, nil, windows.SW_SHOWNORMAL)
		}
	}
}

func webOrigin(address string) string {
	parsed, err := url.Parse(address)
	if err != nil || parsed.User != nil {
		return ""
	}
	origin, _ := protocol.Origin(parsed.Scheme + "://" + parsed.Host)
	return origin
}

// These interfaces return allocated LPWSTR values through an output pointer.
func readCOMString(object *comObject, slot int) string {
	var result *uint16
	if err := method(object, slot).call(uintptr(unsafe.Pointer(object)), uintptr(unsafe.Pointer(&result))); err != nil || result == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(result))
	return windows.UTF16PtrToString(result)
}

func (w *hubWindow) pollLogin() {
	if w.checkDone {
		return
	}
	if time.Since(w.started) > 25*time.Second {
		w.finish(fmt.Errorf("The Hub did not display desktop pairing. Update the Hub's Web UI."))
		return
	}
	if w.view == nil || w.checkInFlight {
		return
	}
	script, _ := windows.UTF16PtrFromString(`location.origin === ` + strconv.Quote(w.origin) + ` && window.AgentTetherDesktopVersion === ` + strconv.Quote(desktopVersion) + ` && Boolean(document.querySelector('input[data-testid=desktop-pair-link]'))`)
	handler := combridge.New[scriptCompleted](w)
	defer handler.Close()
	w.checkInFlight = true
	if err := method(w.view, webviewExecuteScript).call(uintptr(unsafe.Pointer(w.view)), uintptr(unsafe.Pointer(script)), handler.Ref()); err != nil {
		w.checkInFlight = false
	}
}

func (w *hubWindow) loginResult(status webviewloader.HRESULT, result *uint16) {
	w.checkInFlight = false
	if status >= 0 && result != nil && windows.UTF16PtrToString(result) == "true" {
		w.checkDone = true
		_, _ = fmt.Fprintln(w.check, "WEBVIEW2_DESKTOP_PAIR_FIELD true")
		_, _ = fmt.Fprintln(w.check, "WEBVIEW2_DESKTOP_VERSION", desktopVersion)
		w.finishDesktopCheck()
	}
}
