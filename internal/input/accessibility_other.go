//go:build !darwin

package input

// AccessibilityTrusted reports whether this process may inject input; only
// macOS gates this behind a permission.
func AccessibilityTrusted() bool { return true }
