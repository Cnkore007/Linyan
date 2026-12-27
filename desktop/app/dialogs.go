//go:build wails

package main

import (
	"context"
	"errors"
	"sync"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// DesktopDialogs exposes native user-initiated file and directory selection.
type DesktopDialogs struct {
	mu  sync.RWMutex
	ctx context.Context
}

func (d *DesktopDialogs) setContext(ctx context.Context) {
	d.mu.Lock()
	d.ctx = ctx
	d.mu.Unlock()
}

func (d *DesktopDialogs) currentContext() (context.Context, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.ctx == nil {
		return nil, errors.New("文件选择暂不可用")
	}
	return d.ctx, nil
}

func (d *DesktopDialogs) ChooseFile() (string, error) {
	ctx, err := d.currentContext()
	if err != nil {
		return "", err
	}
	return runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{Title: "选择本机文件"})
}

func (d *DesktopDialogs) ChooseDirectory() (string, error) {
	ctx, err := d.currentContext()
	if err != nil {
		return "", err
	}
	return runtime.OpenDirectoryDialog(ctx, runtime.OpenDialogOptions{Title: "选择本机文件夹"})
}
