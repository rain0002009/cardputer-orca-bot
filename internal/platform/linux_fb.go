//go:build linux

package platform

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/wuji/cardputer-orca-bot/internal/input"
	"github.com/wuji/cardputer-orca-bot/internal/render"
)

const (
	fbiogetVScreenInfo = 0x4600
	fbiogetFScreenInfo = 0x4602
)

// Linux <linux/fb.h> structs matching arm64/amd64 kernel ABI.
type fbBitfield struct {
	Offset   uint32
	Length   uint32
	MsbRight uint32
}

type fbVarScreenInfo struct {
	XRes         uint32
	YRes         uint32
	XResVirtual  uint32
	YResVirtual  uint32
	XOffset      uint32
	YOffset      uint32
	BitsPerPixel uint32
	Grayscale    uint32
	Red          fbBitfield
	Green        fbBitfield
	Blue         fbBitfield
	Transp       fbBitfield
	Nonstd       uint32
	Activate     uint32
	Height       uint32
	Width        uint32
	AccelFlags   uint32
	Pixclock     uint32
	LeftMargin   uint32
	RightMargin  uint32
	UpperMargin  uint32
	LowerMargin  uint32
	HsyncLen     uint32
	VsyncLen     uint32
	Sync         uint32
	Vmode        uint32
	Rotate       uint32
	Colorspace   uint32
	Reserved     [4]uint32
}

type fbFixScreenInfo struct {
	ID          [16]byte
	SmemStart   uintptr
	SmemLen     uint32
	Type        uint32
	TypeAux     uint32
	Visual      uint32
	XPanStep    uint16
	YPanStep    uint16
	YWrapStep   uint16
	_           uint16
	LineLength  uint32
	MMIOStart   uintptr
	MMIOLen     uint32
	Accel       uint32
	Cap         uint16
	Reserved    [2]uint16
}

type linuxFBBackend struct {
	fbPath     string
	fbFile     *os.File
	fbMem      []byte
	shadow     []byte
	xres       int
	yres       int
	bpp        int
	lineLength int

	inputMode  string
	inputFiles []*os.File
	ttyFD      int
	origTerm   *unix.Termios

	events   chan input.Event
	stopCh   chan struct{}
	closeMu  sync.Mutex
	closed   bool
	wg       sync.WaitGroup
}

// NewBackend opens the CardputerZero Linux framebuffer (/dev/fb_lcd or /dev/fb0)
// and keyboard input (/dev/input/event* evdev with automatic TTY raw-mode fallback).
func NewBackend(opts Options) (Backend, error) {
	fbPath, fbFile, vinfo, finfo, err := openFramebuffer(opts.FBDevice)
	if err != nil {
		return nil, err
	}

	xres := int(vinfo.XRes)
	yres := int(vinfo.YRes)
	bpp := int(vinfo.BitsPerPixel)
	lineLen := int(finfo.LineLength)
	if lineLen <= 0 {
		lineLen = xres * (bpp / 8)
	}
	if bpp != 16 && bpp != 32 {
		_ = fbFile.Close()
		return nil, fmt.Errorf("unsupported framebuffer bpp=%d on %s", bpp, fbPath)
	}

	screenSize := lineLen * yres
	mem, mmapErr := unix.Mmap(int(fbFile.Fd()), 0, screenSize, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	var shadow []byte
	if mmapErr != nil {
		mem = nil
		shadow = make([]byte, screenSize)
	}

	b := &linuxFBBackend{
		fbPath:     fbPath,
		fbFile:     fbFile,
		fbMem:      mem,
		shadow:     shadow,
		xres:       xres,
		yres:       yres,
		bpp:        bpp,
		lineLength: lineLen,
		ttyFD:      -1,
		events:     make(chan input.Event, 128),
		stopCh:     make(chan struct{}),
	}

	b.startInput(opts.InputMode, opts.InputDevice)
	return b, nil
}

func openFramebuffer(explicit string) (string, *os.File, fbVarScreenInfo, fbFixScreenInfo, error) {
	candidates := []string{}
	if strings.TrimSpace(explicit) != "" {
		candidates = append(candidates, explicit)
	}
	if envFB := strings.TrimSpace(os.Getenv("APPLAUNCH_LINUX_FBDEV_DEVICE")); envFB != "" {
		candidates = append(candidates, envFB)
	}
	candidates = append(candidates, "/dev/fb_lcd", "/dev/fb0")

	var lastErr error
	for _, dev := range candidates {
		f, err := os.OpenFile(dev, os.O_RDWR, 0)
		if err != nil {
			lastErr = err
			continue
		}
		var vinfo fbVarScreenInfo
		var finfo fbFixScreenInfo
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), fbiogetVScreenInfo, uintptr(unsafe.Pointer(&vinfo))); errno != 0 {
			lastErr = fmt.Errorf("FBIOGET_VSCREENINFO %s: %w", dev, errno)
			_ = f.Close()
			continue
		}
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), fbiogetFScreenInfo, uintptr(unsafe.Pointer(&finfo))); errno != 0 {
			lastErr = fmt.Errorf("FBIOGET_FSCREENINFO %s: %w", dev, errno)
			_ = f.Close()
			continue
		}
		return dev, f, vinfo, finfo, nil
	}
	return "", nil, fbVarScreenInfo{}, fbFixScreenInfo{}, fmt.Errorf("open framebuffer failed: %w", lastErr)
}

func (b *linuxFBBackend) Name() string {
	return fmt.Sprintf("linux-fbdev(%s %dx%d@%dbpp, input=%s)", b.fbPath, b.xres, b.yres, b.bpp, b.inputMode)
}

func (b *linuxFBBackend) Present(c *render.Canvas) error {
	target := b.fbMem
	if target == nil {
		target = b.shadow
	}
	if b.bpp == 16 {
		c.WriteRGB565(target, b.xres, b.yres, b.lineLength)
	} else {
		c.WriteBGRA(target, b.xres, b.yres, b.lineLength)
	}
	if b.fbMem == nil && b.fbFile != nil {
		_, err := b.fbFile.WriteAt(b.shadow, 0)
		return err
	}
	return nil
}

func (b *linuxFBBackend) Events() <-chan input.Event {
	return b.events
}

func (b *linuxFBBackend) Close() error {
	b.closeMu.Lock()
	if b.closed {
		b.closeMu.Unlock()
		return nil
	}
	b.closed = true
	close(b.stopCh)
	b.closeMu.Unlock()

	for _, f := range b.inputFiles {
		_ = f.Close()
	}
	if b.ttyFD >= 0 && b.origTerm != nil {
		_ = unix.IoctlSetTermios(b.ttyFD, unix.TCSETS, b.origTerm)
	}
	if b.fbMem != nil {
		_ = unix.Munmap(b.fbMem)
		b.fbMem = nil
	}
	if b.fbFile != nil {
		_ = b.fbFile.Close()
		b.fbFile = nil
	}
	return nil
}

func (b *linuxFBBackend) startInput(mode, explicitDev string) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "auto"
	}

	if mode == "evdev" || mode == "auto" {
		devs := discoverEvdevKeyboards(explicitDev)
		for _, devPath := range devs {
			f, err := os.Open(devPath)
			if err != nil {
				continue
			}
			b.inputFiles = append(b.inputFiles, f)
			layout := detectEvdevLayout(devPath)
			b.wg.Add(1)
			go b.readEvdevLoop(f, layout)
		}
		if len(b.inputFiles) > 0 {
			b.inputMode = fmt.Sprintf("evdev(%d)", len(b.inputFiles))
			return
		}
	}

	if mode == "tty" || mode == "auto" {
		if b.startTTYInput() {
			b.inputMode = "tty"
			return
		}
	}
	b.inputMode = "none"
}

func discoverEvdevKeyboards(explicit string) []string {
	if strings.TrimSpace(explicit) != "" {
		return []string{explicit}
	}
	if envDev := strings.TrimSpace(os.Getenv("INPUT_DEV")); envDev != "" {
		return []string{envDev}
	}

	matches, err := filepath.Glob("/dev/input/event*")
	if err != nil || len(matches) == 0 {
		return nil
	}
	sort.Strings(matches)

	var preferred, fallback []string
	for _, path := range matches {
		base := filepath.Base(path)
		nameBytes, _ := os.ReadFile(filepath.Join("/sys/class/input", base, "device", "name"))
		devName := strings.ToLower(strings.TrimSpace(string(nameBytes)))
		if strings.Contains(devName, "tca8418") || strings.Contains(devName, "keyboard") || strings.Contains(devName, "keypad") {
			preferred = append(preferred, path)
			continue
		}
		if evdevSupportsKeys(path) {
			fallback = append(fallback, path)
		}
	}
	if len(preferred) > 0 {
		return append(preferred, fallback...)
	}
	return fallback
}

func evdevSupportsKeys(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	// EVIOCGBIT(0, 8) -> check EV_KEY bit (1 << 1)
	const eviocgbit0 = 0x80084520
	var bits uint64
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), eviocgbit0, uintptr(unsafe.Pointer(&bits))); errno != 0 {
		return false
	}
	if bits&(1<<EvTypeKey) == 0 {
		return false
	}
	// EVIOCGBIT(EV_KEY, 96) -> check KEY_ESC (1) and KEY_ENTER (28)
	const eviocgbitKey = 0x80604521
	var keyBits [96]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), eviocgbitKey, uintptr(unsafe.Pointer(&keyBits[0]))); errno != 0 {
		return true
	}
	hasEsc := keyBits[KeyEsc/8]&(1<<(KeyEsc%8)) != 0
	hasEnter := keyBits[KeyEnter/8]&(1<<(KeyEnter%8)) != 0
	return hasEsc || hasEnter
}

func detectEvdevLayout(devPath string) EvdevLayout {
	lowerPath := strings.ToLower(devPath)
	if strings.Contains(lowerPath, "cardputer-zero-internal") {
		return EvdevLayoutCardputerZero
	}
	resolved := devPath
	if target, err := filepath.EvalSymlinks(devPath); err == nil && target != "" {
		resolved = target
	}
	base := filepath.Base(resolved)
	nameBytes, err := os.ReadFile(filepath.Join("/sys/class/input", base, "device", "name"))
	if err == nil && strings.Contains(strings.ToLower(string(nameBytes)), "tca8418") {
		return EvdevLayoutCardputerZero
	}
	return EvdevLayoutStandard
}

func (b *linuxFBBackend) readEvdevLoop(f *os.File, layout EvdevLayout) {
	defer b.wg.Done()
	dec := NewEvdevDecoder(layout)
	// On 64-bit Linux (arm64/amd64), struct input_event is 24 bytes:
	// int64 tv_sec, int64 tv_usec, uint16 type, uint16 code, int32 value.
	const evSize = 24
	buf := make([]byte, evSize*16)

	for {
		n, err := f.Read(buf)
		if err != nil || n < evSize {
			select {
			case <-b.stopCh:
				return
			default:
				if err != nil {
					return
				}
				continue
			}
		}
		for off := 0; off+evSize <= n; off += evSize {
			evType := binary.LittleEndian.Uint16(buf[off+16 : off+18])
			code := binary.LittleEndian.Uint16(buf[off+18 : off+20])
			val := int32(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
			if ev, ok := dec.Decode(evType, code, val); ok {
				select {
				case b.events <- ev:
				case <-b.stopCh:
					return
				}
			}
		}
	}
}

func (b *linuxFBBackend) startTTYInput() bool {
	fd := int(os.Stdin.Fd())
	orig, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return false
	}
	raw := *orig
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Iflag &^= unix.IXON | unix.ICRNL | unix.BRKINT | unix.INPCK | unix.ISTRIP
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
		return false
	}
	b.ttyFD = fd
	b.origTerm = orig

	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		buf := make([]byte, 64)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || n <= 0 {
				return
			}
			for _, ev := range ParseTTYBytes(buf[:n]) {
				select {
				case b.events <- ev:
				case <-b.stopCh:
					return
				}
			}
		}
	}()
	return true
}
