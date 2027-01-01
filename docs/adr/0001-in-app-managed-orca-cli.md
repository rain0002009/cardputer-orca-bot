# In-App Managed Orca CLI Provisioning

CardputerZero Apps must run without root privileges, without background services, and as lightweight `.deb` packages for APPLaunch/AppBuilder. Rather than requiring manual installation of `Orca CLI` or bundling it inside the `.deb`, the CardputerZero App provisions a `Managed Orca CLI` on demand in Go into an app-private user directory (`~/.local/share/cardputer-orca-bot/orca/`) by downloading and SHA-256-verifying the official `orca-server-linux-<arch>.tar.gz` release archive, while preferring any pre-existing system/user `orca-ide` first.

## Considered Options

- **`.deb` `postinst` / `Depends`**: Rejected because it requires root and install-time network access, risks violating CardputerZero AppBuilder/Store constraints, and fails when running the standalone binary outside `dpkg`.
- **Offline bundling inside `.deb`**: Rejected because the ARM64 archive is ~75 MB (and full desktop AppImage/deb is 250–350 MB), bloating package size, coupling CLI upgrades to App releases, and complicating upstream redistribution.
- **Executing upstream `install-orca-server.sh` directly**: Rejected because it depends on external shell/download tools, cannot report fine-grained download/extract progress or cancellation on the 320×170 screen, and writes to shared `~/.local/share/orca-server` and `~/.local/bin/orca-ide` directories where it could conflict with user-managed installations.

## Consequences

- The App remains non-root and lightweight, while supporting real-time progress, cancellation, configurable mirror/base URLs (`orca_release_base_url`), and manual atomic updates in Settings.
- Linux binary detection prioritizes `orca-ide` and explicitly avoids invoking bare `/usr/bin/orca` (which may be the GNOME screen reader).
- Uninstalling `Managed Orca CLI` in Settings deletes only the app-private directory, preserves Orca's paired remote host data, and re-probes for a global `orca-ide` installation.
- Because no local Orca runtime runs on CardputerZero, first-time completion with zero paired remote environments routes directly to the pairing view instead of treating an unavailable `local` environment as an error.
