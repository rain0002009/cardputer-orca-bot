# CardputerZero Orca Bots 客户端 (`cardputer-orca-bot`)

专为 **M5Stack CardputerZero**（320×170 屏幕、ARM64 Linux）设计的纯 Go 图形界面应用。通过设备本机安装的 `orca` CLI 连接本机或已配对的远程 Orca 主机上的 Bots，支持中英文混排清晰显示、环境切换、新增远程配对与键盘消息对话。

## 功能特性

- **严格 320×170 软件帧缓冲渲染**：Windows 本地预览与 CardputerZero 真机逐像素一致，零 CGO 依赖（`CGO_ENABLED=0` 即可交叉编译 ARM64）。
- **中英文清晰渲染**：遵循 `CP0_dev.md` 字体规范（字号 ≥ 12px），Linux 优先自动加载系统内置 `Noto CJK Sans`（及 `DejaVu Sans` / `JetBrains Mono`），Windows 预览自动回退微软雅黑（`msyh.ttc`）/ `NotoSansSC` / 黑体，并支持按像素宽度自动折行。
- **完整 Orca CLI 链路**：
  - `orca environment list --json` / `orca environment add --name <name> --pairing-code <code> --json`
  - `orca bot list [--environment <selector>] --json`
  - `orca bot chats --bot <name> [--environment <selector>] --json`
  - `orca agent read orca_session_id:<id> --limit <n> [--environment <selector>] --json`
  - `orca agent send orca_session_id:<id> <text> [--environment <selector>] --json`
  - `orca agent wait <request-id> --timeout <sec> [--environment <selector>] --json`
- **CardputerZero 原生硬件后端**：
  - 显示：自动检测 `APPLAUNCH_LINUX_FBDEV_DEVICE` → `/dev/fb_lcd` → `/dev/fb0`（支持 16-bit RGB565 与 32-bit BGRA，`mmap` + `pwrite` 回退）。
  - 输入：自动识别 TCA8418 键盘（`tca8418c`）及外接 USB 键盘的 `/dev/input/event*` evdev 设备，并在 SSH/终端调试场景下自动回退至 TTY raw mode。
  - 摄像头扫码配对：内置 IMX219 CSI 摄像头通过系统自带 `rpicam-vid` 输出 YUV420 实时取景，纯 Go 解码二维码并预校验 `Runtime Pairing Code`，免去小键盘手打长配对码（无摄像头设备自动回退手动输入）。
- **非 root 规范与配置持久化**：配置保存于 `$HOME/.config/cardputer-orca-bot/config.json`，不安装 root systemd 服务。

## 项目结构

```text
cardputer-orca-bot/
├── app-builder.json              # CardputerZero AppBuilder / Store 元数据清单
├── assets/
│   ├── icon.png                  # 256x256 正方形无圆角无边框应用图标
│   └── screenshots/              # 320x170 实机渲染截图 (01_bots / 02_chat / 03_settings)
├── cmd/
│   ├── cardputer-orca-bot/       # 主程序入口（CLI 参数、主事件循环、截图导出）
│   └── genicon/                  # 256x256 程序化图标生成器
├── internal/
│   ├── camera/                   # rpicam-vid YUV420 实时取景与纯 Go 二维码解码器
│   ├── config/                   # $HOME/.config/cardputer-orca-bot/config.json 读写与校验
│   ├── input/                    # 统一事件模型、TextInput 编辑器与未来语音输入扩展接口
│   ├── orca/                     # CommandRunner 抽象、Orca CLI JSON 客户端、DemoClient
│   ├── platform/                 # Linux fbdev+evdev/TTY 后端 & Windows Win32 预览窗口后端
│   ├── render/                   # 320x170 RGBA 画布、RGB565 转换、TTF/TTC 字体加载与像素折行
│   └── ui/                       # 状态机、首页/聊天/配对/设置帮助视图与截图导出
└── packaging/
    ├── cardputer-orca-bot.desktop
    ├── meta.env
    ├── build.sh
    ├── stage.sh
    └── pack_deb.py               # ARM64 .deb 打包脚本（支持 dpkg-deb 及纯 Python 回退）
```

## Windows 本地预览与调试

### 1. 离线 Demo 模式（推荐首次体验）

无需连接真实 Orca 主机，内置模拟节点与中英文 Bot 对话，默认 3 倍整数像素缩放（960×510 窗口，内部严格 320×170 渲染）：

```powershell
go run ./cmd/cardputer-orca-bot --demo --scale 3
```

### 2. 连接本机及已配对远程 Orca 主机

前提：本机 `PATH` 中已有 `orca` CLI：

```powershell
go run ./cmd/cardputer-orca-bot --scale 3
# 或指定默认进入某个已配对节点
go run ./cmd/cardputer-orca-bot --env my-server --scale 3
# 或通过命令行临时启用全局 HTTP 代理（自动规范化 host:port）
go run ./cmd/cardputer-orca-bot --http-proxy 127.0.0.1:7890 --scale 3
```

### 3. 导出 320×170 Store 截图

```powershell
go run ./cmd/cardputer-orca-bot --render-screenshots assets/screenshots
```

## 在 CardputerZero 上安装并配对 `Orca CLI`

### 方式一：应用内自动安装 `Managed Orca CLI`（推荐）

CardputerZero App 启动时会自动按优先级探测本机 `Orca CLI`（显式 `--orca-bin` / 自定义路径 → 全局 `orca-ide` → 应用私有托管副本）。若设备尚未安装 `Orca CLI`，应用会直接进入 320×170 安装引导页：

- 按 `Enter` 确认后，应用将以非 root 权限在纯 Go 内下载官方 `orca-server-linux-arm64.tar.gz`（约 75 MB）、校验 `orca-server-sha256sums.txt`、解压并执行 `--version` 烟雾测试，随后原子激活至 `~/.local/share/cardputer-orca-bot/orca/`（不运行本地 Orca 后台服务，下载过程中可随时按 `ESC` 取消）。
- 如网络访问 GitHub Releases 或远程 Orca 节点受限，可在安装页或设置页按 `7`/`S` 配置 **HTTP 代理**（开关 `http_proxy_enabled` 与代理地址 `http_proxy`）或 **下载镜像源**（`orca_release_base_url`）：
  - **HTTP 代理** 支持 `http://`、`https://`、带认证信息的代理地址以及简写 `host:port`（自动补全为 `http://host:port`），密码在界面与错误提示中自动脱敏显示。
  - 开启后无需重启，立即同时应用于 `Managed Orca CLI` 下载与 `Orca CLI` 子进程调用，并自动绕过本机回环地址（`localhost,127.0.0.1,::1`）；关闭时继承系统 `HTTP_PROXY`/`HTTPS_PROXY` 环境变量。
  - 也可在启动命令行传入 `--http-proxy <address>` 为当前会话启用代理（地址非法时直接报错退出）。
  - 持久化配置位于 `$HOME/.config/cardputer-orca-bot/config.json`（字段 `http_proxy_enabled`、`http_proxy`、`orca_release_base_url`）。
- 安装完成后若尚未配对远程主机，将自动跳转至配对页面；之后也可随时在 **设置 → 更新托管 CLI / 卸载托管 CLI** 中执行原子更新（失败自动回滚）或安全卸载（仅删除应用私有目录、保留远程主机配对数据，并自动重新探测全局 `orca-ide`）。

### 方式二：手动安装全局 `orca-ide` 并配对

1. 若已通过 SSH 登录 CardputerZero 并自行安装了全局 `orca-ide`（位于 `$PATH` 或 `~/.local/bin/orca-ide`），应用会自动复用全局副本而不再重复下载：

   ```bash
   orca-ide --version
   ```

2. 在你的电脑/服务器上的 Orca 中生成配对码（`orca pair`），然后在 CardputerZero 终端或本应用的「配对」界面（按 `5`/`P`）完成配对：

   ```bash
   orca-ide environment add --name my-server --pairing-code "orca://pair?code=..."
   orca-ide environment list --json
   orca-ide bot list --environment my-server --json
   ```

3. 确保运行用户拥有访问 `/dev/fb0`（`video` 组）与 `/dev/input/event*`（`input` 组）的权限（CardputerZero 默认桌面/APPLaunch 用户已配置）。

### 摄像头扫码配对远程主机（推荐）

CardputerZero 内置 IMX219 摄像头，无需手打长 `orca://pair?code=...` 字符串即可快速完成远程主机配对：

1. **在电脑/服务器上生成 `Runtime Pairing Code` 二维码**
   - 请务必使用 `orca pair`（或 Orca Desktop 的 **Remote Orca Servers**）生成的 **`Runtime Pairing Code`**。
   - **注意**：`orca pair --mobile` 生成的是仅限手机 App 使用的 `mobile` 作用域码，`Orca CLI`（`orca environment add`）不支持该码。如果误扫了手机端二维码，应用会保持取景器打开并给出中文提示，直接对准正确二维码重扫即可。
   - 在电脑/服务器终端将 `orca pair` 输出直接渲染为终端二维码（亮色与暗色终端均支持自动识别）：

     ```bash
     # 方式 A：使用 qrencode (Linux / macOS)
     orca pair | grep -o 'orca://pair[^[:space:]]*' | head -n1 | qrencode -t ANSIUTF8

     # 方式 B：使用 Python (pip install qrcode)
     python3 -c 'import re, subprocess, qrcode; out = subprocess.check_output(["orca", "pair"], text=True); m = re.search(r"orca://pair\S+", out); qr = qrcode.QRCode(); qr.add_data(m.group(0)); qr.print_ascii(invert=True)'
     ```

     或者在已有配对链接时直接生成二维码：

     ```bash
     qrencode -t ANSIUTF8 "orca://pair?code=..."
     ```

2. **在 CardputerZero 上扫码并一键确认**
   - 在首页按 `5` / `P`（或首次安装 `Managed Orca CLI` 后自动进入配对页）。检测到可用摄像头时，焦点默认落在 **扫码配对 (F2)**；直接按 `Enter`（或在配对页任意位置按 `F2`）启动 320×170 实时取景器。
   - 将二维码对准取景框中心，识别到有效的 `Runtime Pairing Code` 后，摄像头会立即关闭、自动填入配对码；若节点名称为空，还会从 `endpoint` 自动预填主机名/IP（不会覆盖已手动输入的名称），并将焦点切换至 **确认配对**。
   - 按 `Enter` 确认调用 `orca environment add` 完成配对；取景器超过 60 秒无有效扫码将自动关闭以节省电量，随时按 `ESC` 也可立即取消。

## 交叉编译 ARM64 与 `.deb` 打包部署

### 1. 交叉编译 Linux ARM64 二进制

```powershell
# PowerShell (Windows)
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="arm64"
go build -trimpath -ldflags="-s -w" -o dist/cardputer-orca-bot ./cmd/cardputer-orca-bot
```

```bash
# Bash (Linux / macOS / WSL)
./packaging/build.sh
```

### 2. 生成 ARM64 `.deb` 安装包

```bash
# 使用自带打包脚本（有 dpkg-deb 时自动调用，无 dpkg-deb 时使用纯 Python 打包）
python3 packaging/pack_deb.py --binary dist/cardputer-orca-bot --output-dir dist
```

或在 Linux/WSL 下直接使用 CardputerZero 官方 `AppBuilder/scripts/pack-deb.sh`：

```bash
/path/to/AppBuilder/scripts/pack-deb.sh /path/to/cardputer-orca-bot --output-dir dist
```

### 3. 安装到 CardputerZero

将生成的 `dist/cardputer-orca-bot_0.1.0-1_arm64.deb` 复制到 CardputerZero 并安装：

```bash
sudo dpkg -i cardputer-orca-bot_0.1.0-1_arm64.deb
```

安装后应用会自动出现在 CardputerZero 的 **APPLaunch** 启动器中（图标与 `.desktop` 位于 `/usr/share/APPLaunch/`），也可以在设备终端直接运行：

```bash
/usr/share/APPLaunch/bin/cardputer-orca-bot
```

## 键位说明（对照 `CP0_keys.md`）

| 场景 | 按键 | 功能 |
| :--- | :--- | :--- |
| 全局 | `F1` / `fn+H` / `Alt+H` | 打开/关闭设置与快捷键帮助 |
| 全局 | `Ctrl+Q` | 立即退出应用 |
| 首页 (Bot 列表) | `↑`/`↓` 或 `F`/`X` | 上下选择 Bot 会话（非输入模式支持单键 `F/Z/X/C`） |
| 首页 (Bot 列表) | `←`/`→` / `Z`/`C` / `Tab` / `4` | 切换 Orca Environment 节点 |
| 首页 (Bot 列表) | `5` / `P` | 打开配对弹窗（`orca environment add`） |
| 首页 (Bot 列表) | `6` / `R` / `Ctrl+R` / `F5` | 刷新当前节点 Bots 与会话 |
| 首页 (Bot 列表) | `7` / `S` | 打开系统配置 |
| 首页 (Bot 列表) | `Enter` | 进入选中的 Bot 会话 |
| 首页 (Bot 列表) | `ESC`（2 秒内连按两次） | 退出应用 |
| 配对界面 | `F2` / 选中「扫码配对」按 `Enter` | 启动 320×170 摄像头实时扫码配对（60 秒自动超时） |
| 配对界面 | `Tab` / `↑` / `↓` | 在节点名称、配对码、扫码配对、确认配对间切换焦点 |
| 配对界面 | `Enter` / `ESC` | 确认当前项（提交配对或扫码）/ 返回首页 |
| 扫码取景界面 | `ESC` / `Ctrl+Q` | 立即关闭摄像头返回配对页 / 立即退出应用 |
| 聊天界面 | 键盘字符 + `Enter` | 发送消息并等待 Bot 回复后自动刷新 |
| 聊天界面 | `↑`/`↓` / `PageUp`/`PageDown` | 滚动浏览历史消息（不中断底部输入） |
| 聊天界面 | `←`/`→` / `Home`/`End` | 移动输入框光标 |
| 聊天界面 | `Backspace` / `Delete`(`fn+Backspace`) | 向左 / 向右删除字符 |
| 聊天界面 | `Ctrl+U` / `Ctrl+K` | 清空光标前 / 光标后输入文本 |
| 聊天界面 | `Ctrl+R` / `F5` | 手动刷新会话记录 |
| 聊天界面 | `ESC` | 返回 Bot 会话列表 |

## 后续语音输入扩展接口

本次版本聚焦键盘输入与纯文字展示（`app-builder.json` 中 `microphone: false`），但在 `internal/input/input.go` 中已预留清晰的扩展点：

```go
type EventSource interface {
    Events() <-chan Event
    Close() error
}
```

后续如需接入 CardputerZero 的 ES8389 麦克风 / PipeWire 与 ASR 服务（例如长按 `TAB` 触发录音转文字），只需实现 `input.EventSource` 并将识别结果以 `input.Event{Kind: input.EventTextCommit, Text: transcript}` 写入主事件循环即可，无需改动 UI 状态机或聊天渲染逻辑。
