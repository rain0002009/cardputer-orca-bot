//go:build windows

package platform

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unicode"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/wuji/cardputer-orca-bot/internal/input"
	"github.com/wuji/cardputer-orca-bot/internal/render"
)

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	gdi32                = windows.NewLazySystemDLL("gdi32.dll")
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procShowWindow       = user32.NewProc("ShowWindow")
	procUpdateWindow     = user32.NewProc("UpdateWindow")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procBeginPaint       = user32.NewProc("BeginPaint")
	procEndPaint         = user32.NewProc("EndPaint")
	procInvalidateRect   = user32.NewProc("InvalidateRect")
	procAdjustWindowRect = user32.NewProc("AdjustWindowRectEx")
	procLoadCursorW      = user32.NewProc("LoadCursorW")
	procGetKeyState      = user32.NewProc("GetKeyState")
	procStretchDIBits    = gdi32.NewProc("StretchDIBits")
	procSetStretchMode   = gdi32.NewProc("SetStretchBltMode")
)

const (
	wsOverlapped  = 0x00000000
	wsCaption     = 0x00C00000
	wsSysMenu     = 0x00080000
	wsMinimizeBox = 0x00020000
	wsVisible     = 0x10000000

	cwUseDefault = 0x80000000
	swShow       = 5
	idcArrow     = 32512

	wmDestroy    = 0x0002
	wmPaint      = 0x000F
	wmClose      = 0x0010
	wmEraseBkgnd = 0x0014
	wmKeyDown    = 0x0100
	wmChar       = 0x0102
	wmSysKeyDown = 0x0104

	vkBack   = 0x08
	vkTab    = 0x09
	vkReturn = 0x0D
	vkShift  = 0x10
	vkCtrl   = 0x11
	vkMenu   = 0x12
	vkEscape = 0x1B
	vkPrior  = 0x21
	vkNext   = 0x22
	vkEnd    = 0x23
	vkHome   = 0x24
	vkLeft   = 0x25
	vkUp     = 0x26
	vkRight  = 0x27
	vkDown   = 0x28
	vkInsert = 0x2D
	vkDelete = 0x2E
	vkF1     = 0x70
	vkF2     = 0x71
	vkF3     = 0x72
	vkF4     = 0x73
	vkF5     = 0x74
	vkF6     = 0x75
	vkF7     = 0x76
	vkF8     = 0x77
	vkF9     = 0x78
	vkF10    = 0x79
	vkF11    = 0x7A
	vkF12    = 0x7B

	dibRGBColors = 0
	srccopy      = 0x00CC0020
	colorOnColor = 3
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type rect struct {
	left, top, right, bottom int32
}

type point struct {
	x, y int32
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type bitmapInfo struct {
	bmiHeader bitmapInfoHeader
	bmiColors [1]uint32
}

var (
	winInstanceMu sync.RWMutex
	winInstances  = map[uintptr]*win32Backend{}
	winClassOnce  sync.Once
	winClassErr   error
	winClassName  = windows.StringToUTF16Ptr("CardputerZeroOrcaPreview")
)

type win32Backend struct {
	hwnd   uintptr
	scale  int
	title  string
	events chan input.Event
	done   chan struct{}

	frameMu sync.Mutex
	bgra    []byte

	closeOnce sync.Once
}

// NewBackend creates a pure-Go Win32 preview window rendering the exact 320x170
// CardputerZero framebuffer with integer pixel scaling.
func NewBackend(opts Options) (Backend, error) {
	scale := opts.Scale
	if scale < 1 {
		scale = 3
	}
	if scale > 6 {
		scale = 6
	}
	title := opts.Title
	if title == "" {
		title = fmt.Sprintf("CardputerZero - Orca Bots (320x170 @ %dx)", scale)
	}

	b := &win32Backend{
		scale:  scale,
		title:  title,
		events: make(chan input.Event, 128),
		done:   make(chan struct{}),
		bgra:   make([]byte, render.ScreenWidth*render.ScreenHeight*4),
	}

	ready := make(chan error, 1)
	go b.windowThread(ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return b, nil
}

func (b *win32Backend) Name() string {
	return fmt.Sprintf("windows-win32(320x170@%dx)", b.scale)
}

func (b *win32Backend) Present(c *render.Canvas) error {
	b.frameMu.Lock()
	c.WriteBGRA(b.bgra, render.ScreenWidth, render.ScreenHeight, render.ScreenWidth*4)
	b.frameMu.Unlock()

	if b.hwnd != 0 {
		procInvalidateRect.Call(b.hwnd, 0, 0)
	}
	return nil
}

func (b *win32Backend) Events() <-chan input.Event {
	return b.events
}

func (b *win32Backend) Close() error {
	b.closeOnce.Do(func() {
		if b.hwnd != 0 {
			procPostMessageW.Call(b.hwnd, wmClose, 0, 0)
		}
		<-b.done
	})
	return nil
}

func (b *win32Backend) windowThread(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(b.done)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	winClassOnce.Do(func() {
		cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   syscall.NewCallback(wndProc),
			hInstance:     hInst,
			hCursor:       cursor,
			lpszClassName: winClassName,
		}
		atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			winClassErr = fmt.Errorf("RegisterClassExW: %w", err)
		}
	})
	if winClassErr != nil {
		ready <- winClassErr
		return
	}

	style := uint32(wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox | wsVisible)
	rc := rect{
		left:   0,
		top:    0,
		right:  int32(render.ScreenWidth * b.scale),
		bottom: int32(render.ScreenHeight * b.scale),
	}
	procAdjustWindowRect.Call(uintptr(unsafe.Pointer(&rc)), uintptr(style), 0, 0)
	winW := rc.right - rc.left
	winH := rc.bottom - rc.top

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(winClassName)),
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(b.title))),
		uintptr(style),
		cwUseDefault,
		cwUseDefault,
		uintptr(winW),
		uintptr(winH),
		0,
		0,
		hInst,
		0,
	)
	if hwnd == 0 {
		ready <- fmt.Errorf("CreateWindowExW: %w", err)
		return
	}

	b.hwnd = hwnd
	winInstanceMu.Lock()
	winInstances[hwnd] = b
	winInstanceMu.Unlock()

	procShowWindow.Call(hwnd, swShow)
	procUpdateWindow.Call(hwnd)
	ready <- nil

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	winInstanceMu.Lock()
	delete(winInstances, hwnd)
	winInstanceMu.Unlock()
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	winInstanceMu.RLock()
	b := winInstances[hwnd]
	winInstanceMu.RUnlock()

	if b == nil {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
		return ret
	}

	switch message {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		b.paint(hdc)
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmKeyDown, wmSysKeyDown:
		if ev, ok := translateWinKey(wParam); ok {
			b.pushEvent(ev)
		}
		return 0
	case wmChar:
		r := rune(wParam)
		mods := currentWinMods()
		if mods&input.ModCtrl == 0 && unicode.IsPrint(r) {
			b.pushEvent(input.Event{
				Kind: input.EventKey,
				Key:  input.KeyEvent{Code: input.KeyRune, Rune: r, Mods: mods},
			})
		}
		return 0
	case wmClose:
		b.pushEvent(input.Event{Kind: input.EventQuit})
		procPostQuitMessage.Call(0)
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func (b *win32Backend) pushEvent(ev input.Event) {
	select {
	case b.events <- ev:
	default:
	}
}

func (b *win32Backend) paint(hdc uintptr) {
	b.frameMu.Lock()
	defer b.frameMu.Unlock()
	if len(b.bgra) == 0 {
		return
	}

	bi := bitmapInfo{
		bmiHeader: bitmapInfoHeader{
			biSize:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			biWidth:    render.ScreenWidth,
			biHeight:   -render.ScreenHeight, // negative => top-down DIB
			biPlanes:   1,
			biBitCount: 32,
		},
	}

	procSetStretchMode.Call(hdc, colorOnColor)
	procStretchDIBits.Call(
		hdc,
		0, 0,
		uintptr(render.ScreenWidth*b.scale),
		uintptr(render.ScreenHeight*b.scale),
		0, 0,
		render.ScreenWidth,
		render.ScreenHeight,
		uintptr(unsafe.Pointer(&b.bgra[0])),
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
		srccopy,
	)
}

func keyDown(vk uintptr) bool {
	state, _, _ := procGetKeyState.Call(vk)
	return (uint16(state) & 0x8000) != 0
}

func currentWinMods() input.Modifiers {
	var m input.Modifiers
	if keyDown(vkShift) {
		m |= input.ModShift
	}
	if keyDown(vkCtrl) {
		m |= input.ModCtrl
	}
	if keyDown(vkMenu) {
		m |= input.ModAlt
	}
	return m
}

func translateWinKey(vk uintptr) (input.Event, bool) {
	mods := currentWinMods()
	var code input.KeyCode
	switch vk {
	case vkEscape:
		code = input.KeyEscape
	case vkReturn:
		code = input.KeyEnter
	case vkTab:
		code = input.KeyTab
	case vkBack:
		code = input.KeyBackspace
	case vkDelete:
		code = input.KeyDelete
	case vkUp:
		code = input.KeyUp
	case vkDown:
		code = input.KeyDown
	case vkLeft:
		code = input.KeyLeft
	case vkRight:
		code = input.KeyRight
	case vkHome:
		code = input.KeyHome
	case vkEnd:
		code = input.KeyEnd
	case vkPrior:
		code = input.KeyPageUp
	case vkNext:
		code = input.KeyPageDown
	case vkInsert:
		code = input.KeyInsert
	case vkF1:
		code = input.KeyF1
	case vkF2:
		code = input.KeyF2
	case vkF3:
		code = input.KeyF3
	case vkF4:
		code = input.KeyF4
	case vkF5:
		code = input.KeyF5
	case vkF6:
		code = input.KeyF6
	case vkF7:
		code = input.KeyF7
	case vkF8:
		code = input.KeyF8
	case vkF9:
		code = input.KeyF9
	case vkF10:
		code = input.KeyF10
	case vkF11:
		code = input.KeyF11
	case vkF12:
		code = input.KeyF12
	default:
		if mods&input.ModCtrl != 0 && vk >= 'A' && vk <= 'Z' {
			return input.Event{
				Kind: input.EventKey,
				Key: input.KeyEvent{
					Code: input.KeyRune,
					Rune: unicode.ToLower(rune(vk)),
					Mods: mods,
				},
			}, true
		}
		return input.Event{}, false
	}

	return input.Event{
		Kind: input.EventKey,
		Key: input.KeyEvent{
			Code: code,
			Mods: mods,
		},
	}, true
}
