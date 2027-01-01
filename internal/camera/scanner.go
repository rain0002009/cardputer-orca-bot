package camera

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

const (
	// DefaultCaptureWidth and DefaultCaptureHeight are both multiples of 64/32
	// so rpicam-vid YUV420 (I420) output has exact row stride == width with zero padding.
	DefaultCaptureWidth  = 640
	DefaultCaptureHeight = 480
	DefaultFramerate     = 15

	// DefaultCaptureRotation compensates for CardputerZero's IMX219 CSI sensor
	// being mounted 180 degrees rotated (inverted both vertically and horizontally)
	// relative to the 320x170 display.
	DefaultCaptureRotation = 180

	// DefaultPreviewWidth and DefaultPreviewHeight match the ViewScanQR viewport
	// on CardputerZero's 320x170 display (y=19..151).
	DefaultPreviewWidth  = 320
	DefaultPreviewHeight = 132
)

// Frame holds a converted RGBA preview image ready to blit onto render.Canvas.
type Frame struct {
	Width  int
	Height int
	RGBA   []byte
}

// ScanEvent carries either a live preview frame, a decoded QR payload, or a stream error.
type ScanEvent struct {
	Frame *Frame
	Code  string
	Err   error
}

// Scanner is the high-level camera QR scanning seam consumed by the UI.
type Scanner interface {
	Available() (bool, string)
	Start(ctx context.Context) (<-chan ScanEvent, error)
}

// StreamConfig configures capture and preview dimensions for a YUV420 stream scanner.
type StreamConfig struct {
	CaptureWidth  int
	CaptureHeight int
	PreviewWidth  int
	PreviewHeight int
}

func (c StreamConfig) normalized() StreamConfig {
	if c.CaptureWidth <= 0 {
		c.CaptureWidth = DefaultCaptureWidth
	}
	if c.CaptureHeight <= 0 {
		c.CaptureHeight = DefaultCaptureHeight
	}
	if c.PreviewWidth <= 0 {
		c.PreviewWidth = DefaultPreviewWidth
	}
	if c.PreviewHeight <= 0 {
		c.PreviewHeight = DefaultPreviewHeight
	}
	return c
}

// StreamOpener opens a raw YUV420 (I420) frame stream. Closing the returned
// io.ReadCloser must unblock any pending Read and release underlying resources.
type StreamOpener func(ctx context.Context) (io.ReadCloser, error)

// YUV420FrameSize returns the exact byte size of one tightly packed I420 frame
// for even width and height, or 0 if dimensions are invalid.
func YUV420FrameSize(width, height int) int {
	if width <= 0 || height <= 0 || width%2 != 0 || height%2 != 0 {
		return 0
	}
	return width*height + 2*(width/2)*(height/2)
}

// YUV420YPlaneToGray copies the full luminance (Y) plane from a YUV420 frame
// into a standalone *image.Gray for high-resolution QR decoding.
func YUV420YPlaneToGray(yuv []byte, width, height int) (*image.Gray, error) {
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("invalid YUV dimensions %dx%d", width, height)
	}
	ySize := width * height
	if len(yuv) < ySize {
		return nil, fmt.Errorf("yuv buffer too short: got %d, need at least %d", len(yuv), ySize)
	}
	pix := make([]byte, ySize)
	copy(pix, yuv[:ySize])
	return &image.Gray{
		Pix:    pix,
		Stride: width,
		Rect:   image.Rect(0, 0, width, height),
	}, nil
}

// YUV420ToPreviewRGBA converts a YUV420 (I420) frame into a center cover-cropped
// RGBA preview image with preserved aspect ratio.
func YUV420ToPreviewRGBA(yuv []byte, srcW, srcH, dstW, dstH int) (*Frame, error) {
	need := YUV420FrameSize(srcW, srcH)
	if need == 0 {
		return nil, fmt.Errorf("invalid YUV420 source dimensions %dx%d", srcW, srcH)
	}
	if dstW <= 0 || dstH <= 0 {
		return nil, fmt.Errorf("invalid preview dimensions %dx%d", dstW, dstH)
	}
	if len(yuv) < need {
		return nil, fmt.Errorf("yuv buffer too short: got %d, need %d", len(yuv), need)
	}

	ySize := srcW * srcH
	uvW := srcW / 2
	uvH := srcH / 2
	uvSize := uvW * uvH

	yPlane := yuv[:ySize]
	uPlane := yuv[ySize : ySize+uvSize]
	vPlane := yuv[ySize+uvSize : ySize+2*uvSize]

	// Preserve aspect ratio via centered cover crop.
	var cropX, cropY, cropW, cropH int
	if srcW*dstH > dstW*srcH {
		cropH = srcH
		cropW = (srcH * dstW) / dstH
		if cropW < 1 {
			cropW = 1
		}
		cropX = (srcW - cropW) / 2
	} else {
		cropW = srcW
		cropH = (srcW * dstH) / dstW
		if cropH < 1 {
			cropH = 1
		}
		cropY = (srcH - cropH) / 2
	}

	rgba := make([]byte, dstW*dstH*4)
	sxMap := make([]int, dstW)
	for dx := 0; dx < dstW; dx++ {
		sx := cropX + (dx*cropW+cropW/2)/dstW
		if sx >= srcW {
			sx = srcW - 1
		}
		sxMap[dx] = sx
	}

	for dy := 0; dy < dstH; dy++ {
		sy := cropY + (dy*cropH+cropH/2)/dstH
		if sy >= srcH {
			sy = srcH - 1
		}
		yRow := sy * srcW
		uvRow := (sy >> 1) * uvW
		dstRow := dy * dstW * 4
		for dx := 0; dx < dstW; dx++ {
			sx := sxMap[dx]
			yVal := int(yPlane[yRow+sx])
			uvIdx := uvRow + (sx >> 1)
			uVal := int(uPlane[uvIdx]) - 128
			vVal := int(vPlane[uvIdx]) - 128

			r := clampByte(yVal + ((359 * vVal) >> 8))
			g := clampByte(yVal - ((88*uVal + 183*vVal) >> 8))
			b := clampByte(yVal + ((454 * uVal) >> 8))

			off := dstRow + dx*4
			rgba[off] = r
			rgba[off+1] = g
			rgba[off+2] = b
			rgba[off+3] = 255
		}
	}

	return &Frame{
		Width:  dstW,
		Height: dstH,
		RGBA:   rgba,
	}, nil
}

func clampByte(v int) byte {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return byte(v)
}

var qrDecodeHints = map[gozxing.DecodeHintType]interface{}{
	gozxing.DecodeHintType_TRY_HARDER: true,
}

// DecodeQRFromGray decodes a QR code directly from a grayscale luminance image.
// It tries normal luminance first and falls back to inverted luminance for
// white-on-black dark-mode terminal QR codes.
func DecodeQRFromGray(gray *image.Gray) (string, bool) {
	if gray == nil {
		return "", false
	}
	b := gray.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return "", false
	}

	var yData []byte
	if gray.Stride == w && len(gray.Pix) >= w*h {
		yData = gray.Pix[:w*h]
	} else {
		yData = make([]byte, w*h)
		for row := 0; row < h; row++ {
			srcOff := row * gray.Stride
			if srcOff+w > len(gray.Pix) {
				return "", false
			}
			copy(yData[row*w:(row+1)*w], gray.Pix[srcOff:srcOff+w])
		}
	}

	src, err := gozxing.NewPlanarYUVLuminanceSource(yData, w, h, 0, 0, w, h, false)
	if err != nil {
		return "", false
	}
	return decodeFromLuminanceSource(src)
}

// DecodeQR decodes a QR code from any Go image.Image, attempting both standard
// black-on-white and inverted white-on-black luminance.
func DecodeQR(img image.Image) (string, bool) {
	if img == nil || img.Bounds().Empty() {
		return "", false
	}
	if gray, ok := img.(*image.Gray); ok {
		return DecodeQRFromGray(gray)
	}
	src := gozxing.NewLuminanceSourceFromImage(img)
	return decodeFromLuminanceSource(src)
}

func decodeFromLuminanceSource(src gozxing.LuminanceSource) (string, bool) {
	reader := qrcode.NewQRCodeReader()
	inv := gozxing.NewInvertedLuminanceSource(src)

	attempts := []gozxing.Binarizer{
		gozxing.NewHybridBinarizer(src),
		gozxing.NewHybridBinarizer(inv),
		gozxing.NewGlobalHistgramBinarizer(src),
		gozxing.NewGlobalHistgramBinarizer(inv),
	}

	for _, bin := range attempts {
		bmp, err := gozxing.NewBinaryBitmap(bin)
		if err != nil {
			continue
		}
		res, err := reader.Decode(bmp, qrDecodeHints)
		reader.Reset()
		if err == nil && res != nil && res.GetText() != "" {
			return res.GetText(), true
		}
	}
	return "", false
}

// StreamScanner reads YUV420 frames from an injectable byte stream, emits
// downscaled RGBA preview frames, and runs QR decoding in a dedicated latest-frame
// worker goroutine so preview rendering never stalls.
type StreamScanner struct {
	cfg   StreamConfig
	open  StreamOpener
	avail func() (bool, string)
}

// NewStreamScanner constructs a Scanner backed by a YUV420 StreamOpener.
func NewStreamScanner(cfg StreamConfig, open StreamOpener, avail func() (bool, string)) *StreamScanner {
	return &StreamScanner{
		cfg:   cfg.normalized(),
		open:  open,
		avail: avail,
	}
}

func (s *StreamScanner) Available() (bool, string) {
	if s.avail != nil {
		return s.avail()
	}
	if s.open == nil {
		return false, "摄像头未初始化"
	}
	return true, ""
}

func (s *StreamScanner) Start(ctx context.Context) (<-chan ScanEvent, error) {
	if ok, reason := s.Available(); !ok {
		if reason == "" {
			reason = "摄像头不可用"
		}
		return nil, errors.New(reason)
	}
	if s.open == nil {
		return nil, errors.New("camera stream opener is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	frameSize := YUV420FrameSize(s.cfg.CaptureWidth, s.cfg.CaptureHeight)
	if frameSize == 0 {
		return nil, fmt.Errorf("invalid capture dimensions %dx%d", s.cfg.CaptureWidth, s.cfg.CaptureHeight)
	}

	runCtx, cancel := context.WithCancel(ctx)
	stream, err := s.open(runCtx)
	if err != nil {
		cancel()
		return nil, err
	}

	events := make(chan ScanEvent, 6)
	qrJobs := make(chan *image.Gray, 1)

	var closeOnce sync.Once
	closeStream := func() {
		closeOnce.Do(func() {
			_ = stream.Close()
		})
	}

	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		<-runCtx.Done()
		closeStream()
	}()

	var qrWG sync.WaitGroup
	qrWG.Add(1)
	go func() {
		defer qrWG.Done()
		for gray := range qrJobs {
			if runCtx.Err() != nil {
				return
			}
			if code, ok := DecodeQRFromGray(gray); ok {
				if runCtx.Err() != nil {
					return
				}
				select {
				case events <- ScanEvent{Code: code}:
				case <-runCtx.Done():
					return
				}
			}
		}
	}()

	go func() {
		var readErr error
		defer func() {
			cancel()
			close(qrJobs)
			qrWG.Wait()
			<-watcherDone
			if readErr != nil && ctx.Err() == nil {
				select {
				case events <- ScanEvent{Err: readErr}:
				case <-ctx.Done():
				}
			}
			close(events)
		}()

		buf := make([]byte, frameSize)
		for {
			if runCtx.Err() != nil {
				return
			}
			if _, err := io.ReadFull(stream, buf); err != nil {
				if runCtx.Err() == nil {
					if err == io.EOF || err == io.ErrUnexpectedEOF {
						readErr = errors.New("摄像头视频流已意外结束")
					} else {
						readErr = err
					}
				}
				return
			}

			if gray, err := YUV420YPlaneToGray(buf, s.cfg.CaptureWidth, s.cfg.CaptureHeight); err == nil {
				select {
				case qrJobs <- gray:
				default:
					select {
					case <-qrJobs:
					default:
					}
					select {
					case qrJobs <- gray:
					default:
					}
				}
			}

			if frame, err := YUV420ToPreviewRGBA(buf, s.cfg.CaptureWidth, s.cfg.CaptureHeight, s.cfg.PreviewWidth, s.cfg.PreviewHeight); err == nil {
				select {
				case events <- ScanEvent{Frame: frame}:
				default:
					// Drop stale preview frame under UI backpressure.
				}
			}
		}
	}()

	return events, nil
}

type unavailableScanner struct {
	reason string
}

// NewUnavailableScanner returns a Scanner stub that always reports unavailable.
func NewUnavailableScanner(reason string) Scanner {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "当前平台不支持内置摄像头扫码"
	}
	return &unavailableScanner{reason: reason}
}

func (u *unavailableScanner) Available() (bool, string) {
	return false, u.reason
}

func (u *unavailableScanner) Start(_ context.Context) (<-chan ScanEvent, error) {
	return nil, errors.New(u.reason)
}

// rpicamVidArgs builds the CLI flags passed to `rpicam-vid` for YUV420 streaming
// on CardputerZero, including the 180-degree hardware sensor rotation.
func rpicamVidArgs() []string {
	return []string{
		"--nopreview",
		"--timeout", "0",
		"--codec", "yuv420",
		"--width", strconv.Itoa(DefaultCaptureWidth),
		"--height", strconv.Itoa(DefaultCaptureHeight),
		"--framerate", strconv.Itoa(DefaultFramerate),
		"--rotation", strconv.Itoa(DefaultCaptureRotation),
		"-o", "-",
	}
}

// parseRpicamListCameras parses `rpicam-hello --list-cameras` / `rpicam-vid --list-cameras`
// output to determine whether at least one CSI camera is detected.
func parseRpicamListCameras(output string) bool {
	lower := strings.ToLower(output)
	if strings.Contains(lower, "no cameras available") {
		return false
	}
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) < 3 {
			continue
		}
		// Numbered camera entry format: "0 : imx219 [3280x2464 ...]"
		idx := 0
		for idx < len(trimmed) && trimmed[idx] >= '0' && trimmed[idx] <= '9' {
			idx++
		}
		if idx == 0 {
			continue
		}
		rest := strings.TrimSpace(trimmed[idx:])
		if strings.HasPrefix(rest, ":") {
			desc := strings.TrimSpace(strings.TrimPrefix(rest, ":"))
			if desc != "" {
				return true
			}
		}
	}
	return false
}

// tailBuffer is a concurrency-safe ring buffer retaining the last max bytes written.
type tailBuffer struct {
	mu   sync.Mutex
	buf  []byte
	max  int
	pos  int
	full bool
}

func newTailBuffer(max int) *tailBuffer {
	if max <= 0 {
		max = 4096
	}
	return &tailBuffer{
		buf: make([]byte, max),
		max: max,
	}
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	origLen := len(p)
	if origLen == 0 {
		return 0, nil
	}
	if len(p) >= t.max {
		copy(t.buf, p[len(p)-t.max:])
		t.pos = 0
		t.full = true
		return origLen, nil
	}

	first := t.max - t.pos
	if len(p) <= first {
		copy(t.buf[t.pos:], p)
		t.pos += len(p)
		if t.pos == t.max {
			t.pos = 0
			t.full = true
		}
	} else {
		copy(t.buf[t.pos:], p[:first])
		rem := len(p) - first
		copy(t.buf[0:], p[first:])
		t.pos = rem
		t.full = true
	}
	return origLen, nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()

	if !t.full {
		return string(t.buf[:t.pos])
	}
	out := make([]byte, t.max)
	n := copy(out, t.buf[t.pos:])
	copy(out[n:], t.buf[:t.pos])
	return string(out)
}

// extractRpicamStderrError selects the most relevant trailing error line from
// rpicam-vid/libcamera stderr: preferring the last line containing "error" or
// "failed" (case-insensitive), else the last non-INFO non-empty line, else the
// last non-empty line.
func extractRpicamStderrError(raw string) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

	var lastNonInfo string
	var lastNonEmpty string
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if lastNonEmpty == "" {
			lastNonEmpty = line
		}
		lower := strings.ToLower(line)
		if strings.Contains(lower, "error") || strings.Contains(lower, "failed") {
			return line
		}
		if lastNonInfo == "" && !isRpicamInfoLine(line) {
			lastNonInfo = line
		}
	}
	if lastNonInfo != "" {
		return lastNonInfo
	}
	return lastNonEmpty
}

func isRpicamInfoLine(line string) bool {
	return strings.Contains(line, " INFO ") ||
		strings.HasPrefix(line, "INFO ") ||
		strings.HasPrefix(line, "INFO:") ||
		strings.HasPrefix(line, "[INFO]")
}

type probeState int

const (
	probePending probeState = iota
	probeReady
	probeTimedOut
)

// cameraProbe runs a potentially slow camera availability probe asynchronously
// so UI callers never block for seconds, and retries after transient timeouts.
type cameraProbe struct {
	mu           sync.Mutex
	state        probeState
	available    bool
	unavailMsg   string
	running      bool
	done         chan struct{}
	retryAfter   time.Time
	runFn        func() (avail bool, unavailMsg string, timedOut bool)
	localCheckFn func() bool
	fastWait     time.Duration
	retryBackoff time.Duration
	nowFn        func() time.Time
}

func newCameraProbe(
	runFn func() (bool, string, bool),
	localCheckFn func() bool,
	fastWait time.Duration,
	retryBackoff time.Duration,
) *cameraProbe {
	p := &cameraProbe{
		state:        probePending,
		runFn:        runFn,
		localCheckFn: localCheckFn,
		fastWait:     fastWait,
		retryBackoff: retryBackoff,
		nowFn:        time.Now,
	}
	p.mu.Lock()
	p.startLocked()
	p.mu.Unlock()
	return p
}

func (p *cameraProbe) startLocked() chan struct{} {
	if p.running && p.done != nil {
		return p.done
	}
	done := make(chan struct{})
	p.done = done
	p.running = true
	p.state = probePending

	go func() {
		defer close(done)
		avail, msg, timedOut := p.runFn()

		p.mu.Lock()
		defer p.mu.Unlock()
		p.running = false
		if timedOut {
			p.state = probeTimedOut
			p.available = false
			p.unavailMsg = msg
			p.retryAfter = p.nowFn().Add(p.retryBackoff)
			return
		}
		p.state = probeReady
		p.available = avail
		p.unavailMsg = msg
	}()
	return done
}

func (p *cameraProbe) Available() (bool, string) {
	p.mu.Lock()
	switch p.state {
	case probeReady:
		avail, msg := p.available, p.unavailMsg
		p.mu.Unlock()
		return avail, msg
	case probeTimedOut:
		if p.nowFn().Before(p.retryAfter) {
			avail, msg := p.available, p.unavailMsg
			p.mu.Unlock()
			return avail, msg
		}
		done := p.startLocked()
		p.mu.Unlock()
		return p.waitBrieflyOrFallback(done)
	default:
		done := p.startLocked()
		p.mu.Unlock()
		return p.waitBrieflyOrFallback(done)
	}
}

func (p *cameraProbe) waitBrieflyOrFallback(done chan struct{}) (bool, string) {
	if done != nil && p.fastWait > 0 {
		timer := time.NewTimer(p.fastWait)
		select {
		case <-done:
			timer.Stop()
			p.mu.Lock()
			avail, msg := p.available, p.unavailMsg
			p.mu.Unlock()
			return avail, msg
		case <-timer.C:
		}
	}
	if p.localCheckFn != nil && p.localCheckFn() {
		return true, ""
	}
	return false, "正在检测摄像头，请稍候重试"
}
