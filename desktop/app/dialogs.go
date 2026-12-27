//go:build wails

package main

import (
	"context"
	"errors"
	"io"
	"os"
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

// ChooseReadableDirectory checks only the folder selected in this dialog.
func (d *DesktopDialogs) ChooseReadableDirectory() (string, error) {
	path, err := d.ChooseDirectory()
	if err != nil || path == "" {
		return path, err
	}
	dir, err := os.Open(path)
	if err != nil {
		return "", errors.New("无法打开所选文件夹")
	}
	defer dir.Close()
	if _, err = dir.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("无法读取所选文件夹")
	}
	return path, nil
}
