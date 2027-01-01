//go:build !linux

package camera

// NewDefaultScanner returns an unavailable camera stub on non-Linux platforms.
func NewDefaultScanner() Scanner {
	return NewUnavailableScanner("当前平台不支持内置摄像头扫码")
}
