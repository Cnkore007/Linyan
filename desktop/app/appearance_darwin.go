//go:build wails && darwin

package main

/*
#include <stdlib.h>
void LinyanConfigureSurface(void);
char *LinyanFontFamilies(void);
*/
import "C"
import (
	"context"
	"strings"
	"unsafe"
)

func configureSurface(context.Context) { C.LinyanConfigureSurface() }

// FontFamilies supplies the same local font choices as the native preview.
func (*DesktopDialogs) FontFamilies() []string {
	value := C.LinyanFontFamilies()
	defer C.free(unsafe.Pointer(value))
	return strings.Split(C.GoString(value), "\n")
}
