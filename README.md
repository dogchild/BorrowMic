# BorrowMic（借麦）

BorrowMic（借麦）是把 Android 11+ 手机当作 Windows 电脑麦克风使用的本地工具。手机端无需安装 App；电脑端由两个 Go 程序组成：`BorrowMic.exe` 是无控制台窗口的常驻后台（采音、剪贴板同步与系统托盘），`BorrowMicUI.exe` 是按需启动的图形设置页（Wails v3 + WebView2，关闭即退出并释放 WebView2）。程序通过 scrcpy 采集手机音频，并复用本机已有的虚拟声卡，让会议、录音软件可以直接把手机当作麦克风输入。

## 功能特点

- 手机端 0 安装、无需 root，不依赖浏览器或扫码页面。
- 支持 USB 有线 ADB 和局域网无线 ADB，断线后可自动等待重连。
- 使用便携版 scrcpy 采集音频，电脑端自带 `adb.exe`，不依赖系统全局 ADB。
- 复用本机已有的虚拟声卡：优先 `Steam Streaming Microphone`，其次 `VB-CABLE`；两者都不存在时会提示安装 VB-CABLE。运行期间只临时切换默认录音，退出时恢复原默认录音，不修改系统默认播放。
- 可在借麦运行时附带手机 ↔ 电脑双向剪贴板同步（纯文本，仅手机亮屏并解锁时可用）；默认随借麦启动，命令行可用 `-Clipboard` / `-NoClipboard`，桌面模式在设置页或 `config.json` 关闭。
- 图形设置页（`BorrowMicUI.exe`）采用多标签布局：
  - 「连接」：显示本地保存的无线设备（当前后台会话使用的那台标在线/使用中，其余默认离线，不逐个探测）和实时查询到的 USB 设备；每台可点击「连接」切换，顶部有「断开所有」。
  - 「功能」：开关麦克风、剪贴板同步与“启动时仅驻留托盘”；点「保存」后前两项热生效，启动方式下次生效。
  - 「日志」：后台在内存中保留最近日志，打开本页时才加载并增量刷新。
- 轻量系统托盘：纯 Go 常驻后台，不依赖 WebView2；默认启动时打开设置页，关闭设置页后后台与托盘继续驻留，再次运行 `BorrowMic.exe`、双击托盘图标或右键“打开设置”可重新打开。
- 桌面模式不显示命令行窗口，后台日志统一在设置页「日志」标签页查看；显式运行参数（如 `-Status`、`-Pair`、`-Clipboard`、`-NoClipboard`、`-Mode` 等）仍按命令行模式运行并输出到当前终端。
- 正常退出或强制关闭时，通过 Windows Job Object 自动结束 scrcpy 和本工具专用 ADB server。

## 工作原理

手机端不需要安装 App。程序通过 ADB 临时启动 scrcpy-server，以 shell 身份调用 Android 音频接口采集麦克风，再由电脑端的 `scrcpy.exe` 播放到虚拟声卡；会议或录音软件从对应的虚拟录音端读取声音。

```text
手机麦克风
   │  scrcpy-server（ADB 临时启动，无 APK）
   ▼
scrcpy.exe（Opus 音频）
   ▼
虚拟声卡（Steam Streaming Microphone 或 VB-CABLE）
   ├─ 输出端：只接收 scrcpy 的音频
   └─ 录音端：暴露给会议 / 录音软件
```

虚拟声卡是必要环节：scrcpy 只能把声音输出到 Windows 播放端点，需要借助虚拟回环设备把声音送进麦克风输入。程序运行期间不会修改系统默认播放设备，只临时切换默认录音，并把 scrcpy 的输出按应用路由到虚拟声卡。

## 环境要求

- Windows 10/11 x64（桌面模式与图形设置页需要 Microsoft Edge WebView2 Runtime；Windows 11 自带，Windows 10 通常已随 Edge 安装，缺失时可从微软官网安装 Evergreen Runtime。纯命令行模式不需要 WebView2）
- Android 11（SDK 30）及以上，手机开启“开发者选项”和“USB 调试”
- scrcpy Windows x64 便携版（已随仓库提供在 `scrcpy\`）
- 虚拟声卡端点：优先使用已有的 `Steam Streaming Microphone`，没有时使用 `VB-CABLE`；两者都不存在时请自行安装 [VB-CABLE](https://vb-audio.com/Cable/)
- 仅在运行 `-Probe` 时需要 `ffmpeg`（从 PATH 查找）
- 从源码构建需要 Go 1.27.5 或更高版本（运行已构建的程序不需要安装 Go）

## 快速开始

### 1. 获取程序

仓库已包含 scrcpy 便携包（位于 `scrcpy\`），无需另行下载。`BorrowMic.exe` 和 `BorrowMicUI.exe` 不纳入 Git，可以直接从 [Releases](https://github.com/dogchild/BorrowMic/releases) 下载便携包（推荐，已包含两个 exe、scrcpy 与文档），或分别下载两个 exe 并放在同一目录。也可以从源码构建：

```powershell
.\build.ps1
```

构建产物为根目录下的 `BorrowMic.exe` 和 `BorrowMicUI.exe`，两者需放在同一目录。仅在修改设置页后端接口（`internal/settings` 或 `cmd/borrowmic-ui/service.go` 暴露的方法）后，需要重新生成前端 JS 绑定：

```powershell
wails3 generate bindings -b -d cmd/borrowmic-ui/web/bindings ./cmd/borrowmic-ui
```

### 2. 连接手机

- **USB（推荐）**：用支持数据传输的 USB 线连接电脑，在手机上勾选“始终允许 USB 调试”并确认。
- **无线**：手机和电脑连接同一 Wi-Fi，打开手机的“无线调试”，任选一种方式配对：
  - **图形设置页（推荐）**：运行 `BorrowMic.exe`（默认打开设置页并驻留后台），在「连接」页点击「配对新手机」，按手机弹窗填写配对地址和 6 位配对码。配对成功或后台成功连接过的无线手机会自动保存到本地列表，之后可在连接页点击该设备的「连接」指定使用，或设为默认/删除；连接另一台设备会自动停止当前会话并切换。
  - **命令行**：双击 `启动无线ADB配对.cmd`，按提示输入配对地址、配对码和连接地址。输入 IP 与端口时用空格分隔，例如 `100 45678`。

> 也可以单独运行 `BorrowMicUI.exe` 进行配对和保存配置，但「连接」「断开所有」「日志」「热应用功能」需要 `BorrowMic.exe` 后台正在运行；否则会提示“借麦后台未运行”。要开始采音，请先运行 `BorrowMic.exe`，再在连接页点击设备的「连接」。

### 3. 开始使用

双击或运行 `BorrowMic.exe`：

```powershell
.\BorrowMic.exe
```

程序默认打开设置页，同时在系统托盘常驻后台。在会议或录音软件中选择程序提示的虚拟麦克风：使用 Steam 时通常为 `麦克风 (Steam Streaming Microphone)`，使用 VB-CABLE 时为 `CABLE Output (VB-Audio Virtual Cable)`；扬声器保持使用耳机或真实扬声器（不要选择虚拟声卡的播放端，否则会形成回声）。

关闭设置窗口只退出设置页并释放 WebView2，后台采音/剪贴板与托盘继续运行；「功能」页保存后前两项立即热生效；「断开所有」会停止当前会话并断开无线 ADB，本次运行不再自动重连（重启或手动点「连接」恢复）。

桌面模式下正常退出请右键托盘图标选择“退出”；带显式运行参数（如 `-Mode`、`-Status`、`-Pair`、`-NoClipboard`）时进入命令行模式，按 `Ctrl+C` 停止。异常退出后可双击 `恢复默认音频设备.cmd` 恢复默认录音。

## 常用参数

| 参数 | 说明 |
| --- | --- |
| 无参数 | 桌面模式：无控制台窗口，常驻系统托盘并默认打开设置页，自动连接手机 |
| `-Mode Auto\|Usb\|Wireless` | 命令行模式：指定连接模式（不拉起设置页） |
| `-Pair` | 启动无线 ADB 配对向导（命令行；也可用图形设置页配对） |
| `-Tray` | 桌面模式但不自动打开设置页（仅驻留系统托盘；与启动时驻留托盘的配置项等价，不能与其他模式参数同时使用） |
| `-Status` | 只读查看设备、音频端点、配置与运行诊断 |
| `-RestoreAudio` | 恢复上次保存的默认录音设备 |
| `-Probe` | 探测可用的虚拟声卡回环（需要 ffmpeg） |
| `-Clipboard` | 仅运行手机 ↔ 电脑剪贴板双向同步（不采集麦克风，可单独常驻） |
| `-NoClipboard` | 命令行模式下本次不启动剪贴板同步；桌面模式请在设置页关闭或设 `config.json` 的 `ClipboardSync=false` |
| `-Source <来源>` | 指定 Android 音频源，默认 `mic` |
| `-ReconnectSec <秒>` | 断线后自动重连等待时间，默认 `60`，`0` 关闭 |
| `-PauseOnError=false` | 出错退出时不等待按 Enter（默认开启出错暂停） |
| `-Help` | 显示完整参数帮助 |

完整参数、配对步骤、音频路由说明和故障排查见 [Docs/使用说明.md](Docs/使用说明.md)。

## 文档

- [使用说明](Docs/使用说明.md)：安装、连接、完整参数、工作原理、故障排查与卸载
- [第三方许可](Docs/第三方许可.md)：`golang.org/x/sys` 与 Wails v3（MIT）的版权与许可声明

## 注意事项

- 剪贴板同步只同步纯文本，且仅在手机亮屏并解锁时双向同步；锁屏/息屏时两个方向都不同步（原版 scrcpy 同样如此），这不是故障。
- `-ScreenOff` / `-KeepAwake` 等带控制通道的功能，以及部分厂商系统使用剪贴板同步/控制通道时，可能还要求打开“USB 调试（安全设置）”。
- 部分 Android 厂商系统在锁屏/解锁时会重启 adbd，导致无线 ADB 短暂断开；程序默认等待并只重连断开前的那台设备：mDNS 优先、旧地址低频兜底，候选需通过带短超时的 `getprop` 身份校验；连续约 6 秒没有候选通过时自动重启专用 15037 ADB Server 刷新缓存（不影响 5037 端口）。总等待时间受 `-ReconnectSec` 限制，详见《使用说明》。
- 启动自动连接无线时，先检查 ADB 列表中已有设备是否健康且身份匹配，否则 mDNS 优先、旧地址兜底；手动连接已保存设备时先试保存地址，不健康会短时清理后转 mDNS。USB 设备实时识别，不参与无线健康探测。
- 程序只修改默认录音设备，不修改系统默认播放设备；退出时恢复运行前的默认录音。
- 手动调用 `scrcpy\adb.exe` 时请设置 `ANDROID_ADB_SERVER_PORT=15037` 和 `ADB_MDNS_AUTO_CONNECT=0`，避免影响其他 ADB server；后者只禁止 ADB 自动连接 mDNS 设备，不影响程序显式执行 `adb mdns services`。

## 许可与致谢

本项目源码、构建脚本和启动脚本基于 [Apache License 2.0](LICENSE) 发布。

音频采集基于 [Genymobile/scrcpy](https://github.com/Genymobile/scrcpy)：

- Copyright (C) 2018 Genymobile
- Copyright (C) 2018-2026 Romain Vimont
- 许可：Apache License 2.0，scrcpy 的许可文本随包保存在 `scrcpy\LICENSE.txt`

`scrcpy\` 目录随仓库提供，分发时请保留其中的原始许可文件。Go 依赖 `golang.org/x/sys` 使用 BSD-3-Clause 许可，设置页使用 [Wails v3](https://github.com/wailsapp/wails)（MIT 许可），版权、许可与专利声明见 [Docs/第三方许可.md](Docs/第三方许可.md)。

Copyright 2026 BorrowMic contributors