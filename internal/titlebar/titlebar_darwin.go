// Package titlebar makes the title bar of a window look like part of it.
package titlebar

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#include <stdint.h>

static void blend(uintptr_t handle, double r, double g, double b) {
	NSWindow *window = (__bridge NSWindow *)(void *)handle;
	void (^apply)(void) = ^{
		window.titlebarAppearsTransparent = YES;
		window.backgroundColor = [NSColor colorWithSRGBRed:r green:g blue:b alpha:1];
	};
	// Fyne may tell about new settings on any thread, but windows need this one.
	if (NSThread.isMainThread) {
		apply();
	} else {
		dispatch_async(dispatch_get_main_queue(), apply);
	}
}
*/
import "C"

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
)

// Blend gives the title bar of win the color c. The window must be showing.
func Blend(win fyne.Window, c color.Color) {
	native, ok := win.(driver.NativeWindow)
	if !ok {
		return
	}
	rgb := color.NRGBAModel.Convert(c).(color.NRGBA)
	native.RunNative(func(context any) {
		if mac, ok := context.(driver.MacWindowContext); ok && mac.NSWindow != 0 {
			C.blend(C.uintptr_t(mac.NSWindow), C.double(rgb.R)/255, C.double(rgb.G)/255, C.double(rgb.B)/255)
		}
	})
}
