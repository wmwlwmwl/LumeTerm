//go:build !linux || !cgo

package wailsapp

import "github.com/wailsapp/wails/v3/pkg/application"

func setWindowOpacity(*application.WebviewWindow, float64) {}

func setWindowDarkBackground(*application.WebviewWindow) {}
