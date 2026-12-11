//go:build darwin

package input

/*
#cgo LDFLAGS: -framework ApplicationServices
#include <ApplicationServices/ApplicationServices.h>
*/
import "C"

// AccessibilityTrusted reports whether macOS lets this process post input events.
func AccessibilityTrusted() bool { return C.AXIsProcessTrusted() != 0 }
