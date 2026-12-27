//go:build wails && darwin

package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework UniformTypeIdentifiers
#include <stdlib.h>

void LinyanUpdateStatusMenu(const char *json);
void LinyanRemoveStatusMenu(void);
*/
import "C"

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"unsafe"

	wailshell "github.com/Cnkore007/Linyan/desktop/wails"
)

type statusMenuHandler func(string)

var nativeMenuHandler atomic.Pointer[statusMenuHandler]

type statusMenu struct {
	mu     sync.Mutex
	closed bool
}

func newStatusMenu() *statusMenu { return &statusMenu{} }

func (m *statusMenu) start(onAction func(string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		handler := statusMenuHandler(onAction)
		nativeMenuHandler.Store(&handler)
	}
}

func (m *statusMenu) ApplyTrayStatus(status wailshell.TrayStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	payload, err := json.Marshal(status)
	if err != nil {
		return err
	}
	data := C.CString(string(payload))
	defer C.free(unsafe.Pointer(data))
	C.LinyanUpdateStatusMenu(data)
	return nil
}

func (m *statusMenu) close() {
	m.mu.Lock()
	m.closed = true
	nativeMenuHandler.Store(nil)
	m.mu.Unlock()
	C.LinyanRemoveStatusMenu()
}

//export linyanStatusMenuAction
func linyanStatusMenuAction(action *C.char) {
	if handler := nativeMenuHandler.Load(); handler != nil {
		go (*handler)(C.GoString(action))
	}
}
