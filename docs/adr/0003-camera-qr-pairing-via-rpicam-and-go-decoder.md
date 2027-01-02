---
status: superseded by ADR-0004
---

# Camera QR Pairing via rpicam-vid and Pure-Go Decoding

Typing long `orca://pair?code=...` strings on the CardputerZero mini-keyboard is error-prone, while the handheld includes an IMX219 CSI camera. We add an in-app live camera QR scanner that streams YUV420 frames from the pre-installed `rpicam-vid` CLI, decodes QR codes in pure Go, validates and pre-checks `Runtime Pairing Code` payloads before filling the Pairing view, and continues invoking `Orca CLI` (`orca environment add`) for the actual remote host pairing.

## Considered Options

- **Reimplementing the Orca Mobile protocol in Go to accept `orca pair --mobile` QR codes**: Rejected because `orca environment add` explicitly rejects `scope: "mobile"` offers, and bypassing `Orca CLI` to reimplement Orca's E2EE/WebSocket/relay mobile protocol in Go would duplicate upstream protocol complexity and contradict the `Orca CLI` architecture in `CONTEXT.md`. Instead, we detect `mobile`-scoped QR codes upfront and display clear guidance to generate a `Runtime Pairing Code` with `orca pair`.
- **Reading `/dev/video0` directly via Linux V4L2**: Rejected because Raspberry Pi Zero 2 W's `unicam` CSI interface exposes raw 10-bit Bayer RGGB frames on `/dev/video0` without ISP processing; invoking `rpicam-vid --codec yuv420` leverages `bcm2835-isp` for calibrated exposure/white-balance and delivers ready-to-use luminance (`Y`) planes for both 320×170 preview and QR decoding.
- **Shelling out to `zbarimg` for QR decoding**: Rejected because `zbarimg` is not pre-installed on CardputerZero and requiring it would add external `.deb` `Depends`, violating the self-contained non-root package principles established in ADR-0001. A pure-Go QR decoder keeps `CGO_ENABLED=0` cross-compilation intact with zero external package dependencies.

## Consequences

- `app-builder.json` declares `"camera": true`, while desktop preview and camera-less Linux hosts degrade gracefully to manual entry.
- The scanner runs `rpicam-vid` as a managed child process with a 60-second automatic timeout and immediate termination on decode, `ESC`, or app exit to protect battery life and release the CSI camera cleanly.
- Decoded `Runtime Pairing Code` payloads populate the pairing code field and suggest a default node name from the offer's `endpoint` host without overwriting any name the user already typed.
