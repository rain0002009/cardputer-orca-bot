---
status: accepted
---

# LAN HTTP Pairing Receiver Replacing Camera QR Scanning

Real-world testing on CardputerZero showed that `Runtime Pairing Code` payloads produce high-density QR codes that the built-in IMX219 CSI camera cannot reliably focus or decode at 640×480. We supersede ADR-0003 by removing camera QR scanning (`internal/camera`, `gozxing`, `ViewScanQR`, and the `camera` manifest permission) and replacing it with an in-app **LAN Pairing Receiver**: an ephemeral local HTTP listener started only while the pairing receive screen is open, displaying a short URL (`http://<lan-ip>:18765/<4-char-token>`) that accepts a `Runtime Pairing Code` via direct URL query concatenation (`?code=<pairing-code>[&name=<host-name>]`) or a minimal built-in HTML paste form (`POST`).

## Considered Options

- **Keeping IMX219 camera QR scanning at higher resolution or with hardware tuning**: Rejected because `orca://pair?code=...` offers encode ~250+ characters into dense QR matrices that remain unreliable to scan with CardputerZero's fixed-focus CSI sensor, while adding `rpicam-vid` subprocess complexity and the `gozxing` dependency.
- **Hosted external web relay server**: Rejected because relaying a `Runtime Pairing Code` over a third-party or public service introduces external infrastructure maintenance and exposes the offer's `deviceToken` outside the local network; CardputerZero already has direct LAN reachability (`wlan0` + active `avahi-daemon`, no inbound firewall).
- **Displaying a small QR code of the short LAN URL on the 320×170 screen**: Rejected to keep the 320×170 receive screen clean and readable for direct PC browser/`curl` concatenation while eliminating all QR library dependencies from `go.mod`.
- **Auto-executing `orca environment add` immediately on HTTP submission**: Rejected in favor of pre-validating via `ParseRuntimePairingCode`, closing the HTTP listener immediately, and returning to `ViewPair` with the code and node name pre-filled so the user confirms on the handheld before mutating `Orca CLI` environments.

## Consequences

- `app-builder.json` resets `"camera": false`, `internal/camera/` and `github.com/makiuchi-d/gozxing` are removed, and `internal/orca/pairing.go` (`ParseRuntimePairingCode`) is retained to validate incoming HTTP submissions and reject `mobile`-scoped codes with HTTP 400 while keeping the listener open for retry.
- The listener binds on default port `18765` (falling back to an ephemeral port if busy), requires a 4-character unambiguous random one-time path token, auto-closes after 3 minutes, on valid receipt, on `ESC`, or on app exit, and refuses to start on Linux when no LAN IPv4 address is detected (with `127.0.0.1` fallback permitted for local desktop development).
- Valid submissions prioritize an explicit `name` parameter from the URL/form, else fall back to `SuggestedName` from the offer's `endpoint` without overwriting any node name already typed in `ViewPair`.
