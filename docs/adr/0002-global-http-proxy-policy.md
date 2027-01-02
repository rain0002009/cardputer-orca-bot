# Global HTTP Proxy Policy for Downloads and Orca CLI

Users on restricted networks cannot reliably download `Managed Orca CLI` releases from GitHub or reach remote Orca relays without a proxy, yet CardputerZero Apps launched from APPLaunch rarely inherit shell proxy variables. We add a single user-configurable HTTP/HTTPS proxy toggle and address (`http_proxy_enabled` / `http_proxy`) that applies globally to both the in-app `Managed Orca CLI` downloader and `Orca CLI` subprocess invocations, while falling back to inherited OS environment variables when the in-app toggle is off.

## Considered Options

- **Download-only proxy scope**: Rejected because users behind restricted networks may also need `Orca CLI` subprocess traffic (pairing and remote relay communication) to traverse the same proxy without configuring separate system-wide shell variables.
- **Force-direct when toggle is off**: Rejected because explicitly clearing inherited `HTTP_PROXY`/`HTTPS_PROXY` variables by default would break desktop preview and SSH users who already configure proxy variables in their shell environment.
- **Allowing `socks5://` / `socks5h://` schemes**: Rejected because while Go's HTTP transport natively supports SOCKS5, passing `socks5://` in `HTTP_PROXY`/`HTTPS_PROXY` to `Orca CLI` subprocesses is not universally supported across CLI runtimes and would create split behavior where downloads succeed but CLI commands fail.
- **Auto-excluding RFC1918 LAN CIDRs in `NO_PROXY`**: Rejected because CIDR parsing in `NO_PROXY` varies across subprocess runtimes and could unexpectedly bypass proxies for internal hosts; instead, we automatically merge only loopback addresses (`localhost,127.0.0.1,::1`) with any inherited `NO_PROXY`.

## Consequences

- Enabling the in-app proxy overrides `HTTP_PROXY`, `HTTPS_PROXY`, `http_proxy`, and `https_proxy` for `Orca CLI` subprocesses, strips conflicting `ALL_PROXY`/`all_proxy`, merges loopback addresses into `NO_PROXY`/`no_proxy`, and configures the Go downloader transport identically.
- Bare `host:port` entries normalize to `http://host:port` for ergonomic entry on the CardputerZero mini-keyboard; credentials in proxy URLs are accepted but masked in UI display and error output.
- Invalid or unreachable proxy configurations never silently fall back to direct connections when the proxy toggle is enabled.
