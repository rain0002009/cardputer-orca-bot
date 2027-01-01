package camera

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

func generateQRGray(t *testing.T, text string, size int, inverted bool) *image.Gray {
	t.Helper()
	writer := qrcode.NewQRCodeWriter()
	bm, err := writer.Encode(text, gozxing.BarcodeFormat_QR_CODE, size, size, nil)
	if err != nil {
		t.Fatalf("encode QR: %v", err)
	}
	gray := image.NewGray(image.Rect(0, 0, bm.GetWidth(), bm.GetHeight()))
	for y := 0; y < bm.GetHeight(); y++ {
		for x := 0; x < bm.GetWidth(); x++ {
			dark := bm.Get(x, y)
			var v uint8
			if inverted {
				if dark {
					v = 245
				} else {
					v = 12
				}
			} else {
				if dark {
					v = 10
				} else {
					v = 250
				}
			}
			gray.SetGray(x, y, color.Gray{Y: v})
		}
	}
	return gray
}

func makeYUV420FrameWithQR(t *testing.T, width, height int, qrText string, inverted bool) []byte {
	t.Helper()
	frameSize := YUV420FrameSize(width, height)
	if frameSize == 0 {
		t.Fatalf("invalid YUV420 dimensions %dx%d", width, height)
	}
	yuv := make([]byte, frameSize)
	ySize := width * height
	uvSize := (width / 2) * (height / 2)

	// Fill background neutral gray/white and chroma neutral (128).
	bg := byte(240)
	if inverted {
		bg = byte(16)
	}
	for i := 0; i < ySize; i++ {
		yuv[i] = bg
	}
	for i := ySize; i < ySize+2*uvSize; i++ {
		yuv[i] = 128
	}

	if qrText != "" {
		qrSize := 280
		if height < 320 {
			qrSize = height - 20
		}
		qr := generateQRGray(t, qrText, qrSize, inverted)
		ox := (width - qr.Bounds().Dx()) / 2
		oy := (height - qr.Bounds().Dy()) / 2
		for y := 0; y < qr.Bounds().Dy(); y++ {
			for x := 0; x < qr.Bounds().Dx(); x++ {
				yuv[(oy+y)*width+(ox+x)] = qr.GrayAt(x, y).Y
			}
		}
	}
	return yuv
}

func sampleRuntimePairingCode(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"v":            2,
		"endpoint":     "wss://dev.example.com:443/ws",
		"deviceToken":  "tok-test-1234567890",
		"publicKeyB64": "cHVibGljLWtleS1iYXNlNjQ=",
		"scope":        "runtime",
	})
	if err != nil {
		t.Fatalf("marshal sample pairing offer: %v", err)
	}
	return "orca://pair?code=" + base64.RawURLEncoding.EncodeToString(raw)
}

func TestDecodeQR_NormalAndInverted(t *testing.T) {
	payload := sampleRuntimePairingCode(t)

	for _, tc := range []struct {
		name     string
		inverted bool
	}{
		{name: "standard black on white", inverted: false},
		{name: "inverted dark-mode terminal white on black", inverted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gray := generateQRGray(t, payload, 300, tc.inverted)

			got, ok := DecodeQRFromGray(gray)
			if !ok {
				t.Fatalf("DecodeQRFromGray failed to decode %s QR", tc.name)
			}
			if got != payload {
				t.Fatalf("DecodeQRFromGray = %q, want %q", got, payload)
			}

			// Also verify DecodeQR works on *image.RGBA (non-Gray fast path).
			rgba := image.NewRGBA(gray.Bounds())
			for y := 0; y < gray.Bounds().Dy(); y++ {
				for x := 0; x < gray.Bounds().Dx(); x++ {
					v := gray.GrayAt(x, y).Y
					rgba.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
				}
			}
			gotRGBA, ok := DecodeQR(rgba)
			if !ok {
				t.Fatalf("DecodeQR(RGBA) failed to decode %s QR", tc.name)
			}
			if gotRGBA != payload {
				t.Fatalf("DecodeQR(RGBA) = %q, want %q", gotRGBA, payload)
			}
		})
	}
}

func TestDecodeQR_BlankAndNilImages(t *testing.T) {
	if _, ok := DecodeQRFromGray(nil); ok {
		t.Fatalf("expected false for nil gray image")
	}
	if _, ok := DecodeQR(nil); ok {
		t.Fatalf("expected false for nil image")
	}
	blank := image.NewGray(image.Rect(0, 0, 128, 128))
	if _, ok := DecodeQRFromGray(blank); ok {
		t.Fatalf("expected false for blank image")
	}
}

func TestYUV420ToPreviewRGBA_DimensionsAndColors(t *testing.T) {
	const srcW, srcH = DefaultCaptureWidth, DefaultCaptureHeight
	const dstW, dstH = DefaultPreviewWidth, DefaultPreviewHeight

	frameSize := YUV420FrameSize(srcW, srcH)
	if frameSize != 460800 {
		t.Fatalf("YUV420FrameSize(640,480) = %d, want 460800", frameSize)
	}

	makeSolid := func(y, u, v byte) []byte {
		buf := make([]byte, frameSize)
		ySize := srcW * srcH
		uvSize := (srcW / 2) * (srcH / 2)
		for i := 0; i < ySize; i++ {
			buf[i] = y
		}
		for i := 0; i < uvSize; i++ {
			buf[ySize+i] = u
			buf[ySize+uvSize+i] = v
		}
		return buf
	}

	tests := []struct {
		name      string
		y, u, v   byte
		minR, maxR byte
		minG, maxG byte
		minB, maxB byte
	}{
		{name: "white", y: 255, u: 128, v: 128, minR: 250, maxR: 255, minG: 250, maxG: 255, minB: 250, maxB: 255},
		{name: "black", y: 0, u: 128, v: 128, minR: 0, maxR: 5, minG: 0, maxG: 5, minB: 0, maxB: 5},
		{name: "red", y: 76, u: 85, v: 255, minR: 245, maxR: 255, minG: 0, maxG: 10, minB: 0, maxB: 10},
		{name: "green", y: 150, u: 44, v: 21, minR: 0, maxR: 10, minG: 245, maxG: 255, minB: 0, maxB: 10},
		{name: "blue", y: 29, u: 255, v: 107, minR: 0, maxR: 10, minG: 0, maxG: 10, minB: 245, maxB: 255},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			frame, err := YUV420ToPreviewRGBA(makeSolid(tc.y, tc.u, tc.v), srcW, srcH, dstW, dstH)
			if err != nil {
				t.Fatalf("YUV420ToPreviewRGBA error: %v", err)
			}
			if frame.Width != dstW || frame.Height != dstH {
				t.Fatalf("dimensions = %dx%d, want %dx%d", frame.Width, frame.Height, dstW, dstH)
			}
			if len(frame.RGBA) != dstW*dstH*4 {
				t.Fatalf("RGBA len = %d, want %d", len(frame.RGBA), dstW*dstH*4)
			}
			// Sample center pixel.
			off := ((dstH/2)*dstW + dstW/2) * 4
			r, g, b, a := frame.RGBA[off], frame.RGBA[off+1], frame.RGBA[off+2], frame.RGBA[off+3]
			if r < tc.minR || r > tc.maxR || g < tc.minG || g > tc.maxG || b < tc.minB || b > tc.maxB || a != 255 {
				t.Fatalf("center pixel = (%d,%d,%d,%d), out of expected range", r, g, b, a)
			}
		})
	}
}

func TestStreamScanner_PreviewDecodeAndCancel(t *testing.T) {
	payload := sampleRuntimePairingCode(t)
	blankFrame := makeYUV420FrameWithQR(t, DefaultCaptureWidth, DefaultCaptureHeight, "", false)
	qrFrame := makeYUV420FrameWithQR(t, DefaultCaptureWidth, DefaultCaptureHeight, payload, false)

	var streamClosed atomic.Bool
	producerDone := make(chan struct{})

	opener := func(_ context.Context) (io.ReadCloser, error) {
		pr, pw := io.Pipe()
		go func() {
			defer close(producerDone)
			defer pw.Close()

			// Feed a blank frame, then repeated QR frames until pipe closes on cancel.
			frames := [][]byte{blankFrame, qrFrame}
			for i := 0; ; i++ {
				f := frames[0]
				if i >= 1 {
					f = frames[1]
				}
				if _, err := pw.Write(f); err != nil {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
		return &trackingReadCloser{
			ReadCloser: pr,
			onClose: func() {
				streamClosed.Store(true)
			},
		}, nil
	}

	scanner := NewStreamScanner(StreamConfig{}, opener, func() (bool, string) { return true, "" })
	if ok, reason := scanner.Available(); !ok || reason != "" {
		t.Fatalf("Available() = (%v, %q), want (true, \"\")", ok, reason)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events, err := scanner.Start(ctx)
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}

	var gotFrame bool
	var gotCode string
	deadline := time.After(5 * time.Second)
	for !(gotFrame && gotCode != "") {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("events channel closed prematurely (gotFrame=%v, gotCode=%q)", gotFrame, gotCode)
			}
			if ev.Err != nil {
				t.Fatalf("unexpected scan error: %v", ev.Err)
			}
			if ev.Frame != nil {
				if ev.Frame.Width != DefaultPreviewWidth || ev.Frame.Height != DefaultPreviewHeight {
					t.Fatalf("frame size = %dx%d, want %dx%d", ev.Frame.Width, ev.Frame.Height, DefaultPreviewWidth, DefaultPreviewHeight)
				}
				gotFrame = true
			}
			if ev.Code != "" {
				gotCode = ev.Code
			}
		case <-deadline:
			t.Fatalf("timed out waiting for preview frame and QR code (gotFrame=%v, gotCode=%q)", gotFrame, gotCode)
		}
	}

	if gotCode != payload {
		t.Fatalf("decoded QR code = %q, want %q", gotCode, payload)
	}

	// Cancel context and verify stream closes, producer exits, and events channel drains cleanly.
	cancel()

	drainDeadline := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-events:
			if !ok {
				goto drained
			}
		case <-drainDeadline:
			t.Fatalf("timed out waiting for events channel to close after cancel")
		}
	}

drained:
	if !streamClosed.Load() {
		t.Fatalf("expected underlying camera stream to be closed on cancel")
	}
	select {
	case <-producerDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for stream producer goroutine to stop after cancel")
	}
}

func TestUnavailableScanner(t *testing.T) {
	s := NewUnavailableScanner("当前平台不支持内置摄像头扫码")
	ok, reason := s.Available()
	if ok {
		t.Fatalf("Available() = true, want false")
	}
	if reason != "当前平台不支持内置摄像头扫码" {
		t.Fatalf("Available() reason = %q, want %q", reason, "当前平台不支持内置摄像头扫码")
	}
	ch, err := s.Start(context.Background())
	if err == nil {
		t.Fatalf("Start() expected error on unavailable scanner")
	}
	if ch != nil {
		t.Fatalf("Start() expected nil channel on error")
	}

	if NewDefaultScanner() == nil {
		t.Fatalf("NewDefaultScanner() returned nil")
	}
}

func TestStreamScanner_UnexpectedStreamEOFEmitsError(t *testing.T) {
	opener := func(_ context.Context) (io.ReadCloser, error) {
		pr, pw := io.Pipe()
		_ = pw.Close()
		return pr, nil
	}
	scanner := NewStreamScanner(StreamConfig{}, opener, func() (bool, string) { return true, "" })
	events, err := scanner.Start(context.Background())
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}

	var gotErr error
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				if gotErr == nil {
					t.Fatalf("expected error event on unexpected EOF before channel close")
				}
				return
			}
			if ev.Err != nil {
				gotErr = ev.Err
			}
		case <-deadline:
			t.Fatalf("timed out waiting for error event and channel close")
		}
	}
}

func TestDecodeQRFromGray_SubImageStride(t *testing.T) {
	payload := sampleRuntimePairingCode(t)
	qr := generateQRGray(t, payload, 260, true)

	// Embed QR inside a larger Gray image and take a SubImage so Stride != Width.
	canvas := image.NewGray(image.Rect(0, 0, 400, 400))
	for y := 0; y < qr.Bounds().Dy(); y++ {
		for x := 0; x < qr.Bounds().Dx(); x++ {
			canvas.SetGray(50+x, 60+y, qr.GrayAt(x, y))
		}
	}
	sub := canvas.SubImage(image.Rect(50, 60, 50+qr.Bounds().Dx(), 60+qr.Bounds().Dy())).(*image.Gray)
	if sub.Stride == sub.Bounds().Dx() {
		t.Fatalf("expected subimage Stride (%d) != Width (%d)", sub.Stride, sub.Bounds().Dx())
	}

	got, ok := DecodeQRFromGray(sub)
	if !ok {
		t.Fatalf("DecodeQRFromGray failed on sub-image with non-contiguous stride")
	}
	if got != payload {
		t.Fatalf("DecodeQRFromGray(sub) = %q, want %q", got, payload)
	}
}

func TestParseRpicamListCameras(t *testing.T) {
	availableOut := `Available cameras
-----------------
0 : imx219 [3280x2464 10-bit RGGB] (/base/soc/i2c0mux/i2c@1/imx219@10)
    Modes: 'SRGGB10_CSI2P' : 640x480 [206.65 fps]
`
	if !parseRpicamListCameras(availableOut) {
		t.Fatalf("expected camera output to be parsed as available")
	}
	if parseRpicamListCameras("No cameras available!\n") {
		t.Fatalf("expected 'No cameras available!' to be parsed as unavailable")
	}
	if parseRpicamListCameras("") {
		t.Fatalf("expected empty output to be parsed as unavailable")
	}
}

type trackingReadCloser struct {
	io.ReadCloser
	onClose func()
}

func (t *trackingReadCloser) Close() error {
	if t.onClose != nil {
		t.onClose()
	}
	return t.ReadCloser.Close()
}
