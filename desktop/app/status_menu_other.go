//go:build wails && !darwin

package main

import wailshell "github.com/Cnkore007/Linyan/desktop/wails"

type statusMenu struct{}

func newStatusMenu() *statusMenu                               { return nil }
func (*statusMenu) start(func(string))                         {}
func (*statusMenu) close()                                     {}
func (*statusMenu) ApplyTrayStatus(wailshell.TrayStatus) error { return nil }
