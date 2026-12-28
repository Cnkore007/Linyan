//go:build wails && (!darwin || !cgo)

package main

func newDesktopVoice() *DesktopVoice { return &DesktopVoice{} }
