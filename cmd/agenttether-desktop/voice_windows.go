package main

import (
	_ "embed"
	"unsafe"
)

//go:embed voice.js
var voiceScript string

// Windows INPUT has a union sized for MOUSEINPUT, even for keyboard input.
type voiceKeyInput struct {
	kind             uint32
	_                [unsafe.Sizeof(uintptr(0)) - 4]byte
	key, scan        uint16
	flags, timestamp uint32
	extra            uintptr
	_                [8]byte
}

// The Windows voice typing panel inserts text into the focused WebView editor.
// Only the fixed Win+H chord is supported. Never send it to a background window.
func (w *hubWindow) startVoiceTyping() {
	const (
		keyboard = 1
		win      = 0x5b
		up       = 2
	)
	keys := [...]voiceKeyInput{
		{kind: keyboard, key: win}, {kind: keyboard, key: 'H'},
		{kind: keyboard, key: 'H', flags: up}, {kind: keyboard, key: win, flags: up},
	}
	state := user32.NewProc("GetAsyncKeyState")
	for _, key := range []uintptr{win, 0x5c, 0x10, 0x11, 0x12, 'H'} {
		if pressed, _, _ := state.Call(key); pressed&0x8000 != 0 {
			return
		}
	}
	if fg, _, _ := getForegroundWindow.Call(); fg != 0 && fg == w.hwnd {
		user32.NewProc("SendInput").Call(uintptr(len(keys)), uintptr(unsafe.Pointer(&keys[0])), unsafe.Sizeof(keys[0]))
	}
}
