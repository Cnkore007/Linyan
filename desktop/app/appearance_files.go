//go:build wails

package main

import (
	"encoding/json"
	"errors"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"io"
	"os"
)

const preferenceSizeLimit = 65536

var preferenceFilter = []runtime.FileFilter{{DisplayName: "灵衍偏好", Pattern: "*.json"}}

func (d *DesktopDialogs) ImportAppearance() (string, error) {
	ctx, err := d.currentContext()
	if err != nil {
		return "", err
	}
	path, err := runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{Title: "载入外观与交互偏好", Filters: preferenceFilter})
	if err != nil || path == "" {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, preferenceSizeLimit+1))
	if err != nil || len(data) > preferenceSizeLimit || !json.Valid(data) {
		return "", errors.New("无法载入偏好")
	}
	return string(data), nil
}
func (d *DesktopDialogs) ExportAppearance(data string) (bool, error) {
	if len(data) > preferenceSizeLimit || !json.Valid([]byte(data)) {
		return false, errors.New("偏好格式无效")
	}
	ctx, err := d.currentContext()
	if err != nil {
		return false, err
	}
	path, err := runtime.SaveFileDialog(ctx, runtime.SaveDialogOptions{Title: "导出外观与交互偏好", DefaultFilename: "灵衍偏好.json", Filters: preferenceFilter})
	if err != nil || path == "" {
		return false, err
	}
	err = os.WriteFile(path, []byte(data), 0600)
	return err == nil, err
}
