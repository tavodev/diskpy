//go:build !darwin

// Package titlebar makes the title bar of a window look like part of it.
package titlebar

import (
	"image/color"

	"fyne.io/fyne/v2"
)

// Blend is only implemented on macOS.
func Blend(fyne.Window, color.Color) {}
