package main

import (
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/combridge"
)

type comObject = combridge.IUnknownImpl
type comMethod uintptr

// These are the method slots in Microsoft's WebView2.h, including IUnknown's three slots.
const (
	environmentCreateController = 3 // ICoreWebView2Environment

	controllerSetVisible    = 4 // ICoreWebView2Controller
	controllerSetBounds     = 6
	controllerParentMoved   = 23
	controllerClose         = 24
	controllerGetView       = 25
	controllerSetBackground = 27 // ICoreWebView2Controller2

	webviewGetSource        = 4 // ICoreWebView2
	webviewNavigate         = 5
	webviewAddStartupScript = 27
	webviewExecuteScript    = 29
	webviewPostMessage      = 32
	webviewAddWebMessage    = 34
	webviewAddNewWindow     = 44
	webMessageSource        = 3
	webMessageJSON          = 4

	webviewAddCertificateError = 106 // ICoreWebView2_14

	certificateErrorGetStatus      = 3 // ICoreWebView2ServerCertificateErrorDetectedEventArgs
	certificateErrorGetURI         = 4
	certificateErrorGetCertificate = 5
	certificateErrorSetAction      = 7
	certificateToPEM               = 9 // ICoreWebView2Certificate

	newWindowGetURI             = 3 // ICoreWebView2NewWindowRequestedEventArgs
	newWindowSetHandled         = 6
	newWindowGetIsUserInitiated = 8

	certStatusInvalid = 5
	certAlwaysAllow   = 0
)

func method(object *comObject, slot int) comMethod {
	return (*(**[107]comMethod)(unsafe.Pointer(object)))[slot]
}

//go:uintptrescapes
func (m comMethod) call(args ...uintptr) error {
	result, _, _ := syscall.SyscallN(uintptr(m), args...)
	if int32(result) < 0 {
		return syscall.Errno(result)
	}
	return nil
}
