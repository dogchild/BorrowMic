# BorrowMic（借麦）

BorrowMic（借麦）是把 Android 11+ 手机当作 Windows 电脑麦克风使用的本地工具。手机端无需安装 App；电脑端由两个 Go 程序组成：`BorrowMic.exe` 是无控制台窗口的常驻后台（采音、剪贴板同步与系统托盘），`BorrowMicUI.exe` 是按需启动的设置页窗口（Wails v3 + WebView2，关闭即退出并释放 WebView2）。程序通过 scrcpy 采集手机音频，并复用本机已有的虚拟声卡，让会议、录音软件可以直接把手机当作麦克风输入。

## 功能特点

- 手机端 0 安装、无需 root，不依赖浏览器或扫码页面。
- 支持 USB 有线 ADB 和局域网无线 ADB，断线后可自动等待重连。
- 使用便携版 scrcpy 采集音频，电脑端自带 `adb.exe`，不依赖系统全局 ADB。
- 复用本机已有的虚拟声卡：优先 `Steam Streaming Microphone`，其次 `VB-CABLE`；两者都不存在时会提示安装 VB-CABLE。运行期间只临时切换默认录音，退出时恢复原默认录音。
- 可在借麦运行时附带手机 ↔ 电脑双向剪贴板同步（纯文本，仅在手机亮屏并解锁时双向同步）；默认随借麦自动启动，也可用 `-Clipboard` 单独运行，或用 `-NoClipboard` 关闭。手机端无需安装 App。
- 图形化设置页（`BorrowMicUI.exe`）采用多标签布局：「连接」以本地保存的无线手机为主体（连接成功会立即存档，旧版配置中的无线地址会自动补入；列表打开即从本地存档显示，状态先显示离线、确认在线后再更新），并实时显示当前插着的 USB 设备（不存档、无需配对）；每台设备提供「连接」按钮用于手动指定/一键切换，连接页顶部有当前使用状态与全局「断开所有」按钮，保证同一时间只使用一台手机；「功能」勾选麦克风、剪贴板同步以及“启动时直接挂在托盘里，不显示设置界面”，点击「保存」后麦克风/剪贴板立即热生效、无需重启软件（启动方式下次启动生效；文件互传占位即将推出）；「日志」显示后台从启动起持续记录在内存中的最近日志（仅打开标签页时加载刷新）。
- 轻量系统托盘：纯 Go 常驻后台，不依赖 WebView2；默认启动时打开设置页，关闭设置页后后台与托盘继续驻留；双击托盘图标或右键选择“打开设置”可再次打开。正常退出唯一方式是右键托盘图标选择“退出”，会先恢复默认录音并清理 scrcpy 与专用 ADB server。
- 后台运行时不再显示命令行黑色窗口；原控制台输出统一收集到设置页的「日志」标签页。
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

- Windows 10/11 x64；使用图形设置页需要系统已有 Microsoft Edge WebView2 Runtime（Windows 11 自带，Windows 10 通常已随 Edge 安装，缺失时可从微软官网安装 Evergreen Runtime）
- Android 11（SDK 30）及以上，手机开启“开发者选项”和“USB 调试”
- scrcpy Windows x64 便携版（已随仓库提供在 `scrcpy\`）
- 虚拟声卡端点：优先使用已有的 `Steam Streaming Microphone`，没有时使用 `VB-CABLE`；两者都不存在时请自行安装 [VB-CABLE](https://vb-audio.com/Cable/)
- 仅在运行 `-Probe` 时需要 `ffmpeg`
- 从源码构建需要 Go 1.27+（运行已构建的 `BorrowMic.exe` 不需要安装 Go）

## 快速开始

### 1. 获取程序

仓库已包含 scrcpy 便携包（位于 `scrcpy\`），无需另行下载。`BorrowMic.exe` 不纳入 Git，可以直接从 [Releases](https://github.com/dogchild/BorrowMic/releases) 下载便携包或单文件，也可以从源码构建：

```powershell
.\build.ps1
```

构建产物为根目录下的 `BorrowMic.exe` 和 `BorrowMicUI.exe`（两者需放在同一目录）。需要重新构建时：将 Go 加入 PATH，然后在 PowerShell 7 中运行。修改设置页后端服务方法后，还需用 Wails v3 CLI 重新生成前端 JS 绑定（命令见 `AGENTS.md`）。

### 2. 连接手机

- **USB（推荐）**：用支持数据传输的 USB 线连接电脑，在手机上勾选“始终允许 USB 调试”并确认。
- **无线**：手机和电脑连接同一 Wi-Fi，打开手机的“无线调试”，任选一种方式配对：
  - **图形设置页（推荐）**：运行 `BorrowMicUI.exe`，点击「配对新手机」，按手机弹窗填写配对地址和 6 位配对码；配对成功或后台成功连接过的无线手机会自动保存到本地列表，之后可在连接页点击「连接」指定使用，或设为默认/删除。配对面板连接成功后如未立即开始采音，在已保存列表中点击该设备的「连接」即可；连接另一台设备会自动停止当前会话并切换。
  - **命令行**：双击 `启动无线ADB配对.cmd`，按提示输入配对地址、配对码和连接地址。输入 IP 与端口时用空格分隔，例如 `100 45678`。

### 3. 开始使用

双击或运行 `BorrowMic.exe`：

```powershell
.\BorrowMic.exe
```

程序启动后默认打开设置页，同时在系统托盘常驻后台，不再显示命令行窗口。在会议或录音软件中选择程序提示的虚拟麦克风：使用 Steam 时通常为 `麦克风 (Steam Streaming Microphone)`，使用 VB-CABLE 时为 `CABLE Output (VB-Audio Virtual Cable)`；扬声器保持使用耳机或真实扬声器（不要选择虚拟声卡的播放端，否则会形成回声）。正常退出请右键托盘图标选择“退出”；如果程序异常退出，可双击 `恢复默认音频设备.cmd` 恢复默认录音。

关闭设置窗口只会退出设置页进程并释放 WebView2，后台采音/剪贴板同步与托盘继续运行；在「功能」页勾选后点击「保存」：麦克风与剪贴板同步会立即热应用到正在运行的后台，无需重启 `BorrowMic.exe`，热切换其中一个功能不会重启另一个仍在工作的功能；“启动时直接挂在托盘里，不显示设置界面”与后台未运行时的配置在下次启动时生效。只打开设置页也可以直接运行 `BorrowMicUI.exe`。带显式运行参数（如 `-Status`、`-Pair`、`-Clipboard`）时仍按命令行模式运行，不拉起设置页。

连接页的「断开所有」会停止当前采音/剪贴板会话、恢复默认录音并断开所有无线 ADB 连接，本次运行期间不会自动重连，重启软件后恢复自动连接；USB 设备受 ADB 机制限制不会从列表中立刻消失，但会停止采集并显示为未使用。点击另一台设备的「连接」是一键切换，不需要先手动断开。热开启功能时若当前空闲且没有点过「断开所有」，会自动连接；若已手动「断开所有」，只更新功能开关，不自动重连，直到手动点击某台设备的「连接」。

## 常用参数

| 参数 | 说明 |
| --- | --- |
| 无参数 | 桌面模式：无控制台窗口，常驻托盘并默认打开设置页，自动连接手机 |
| `-Mode Auto\|Usb\|Wireless` | 命令行模式：指定连接模式（不拉起设置页） |
| `-Pair` | 启动无线 ADB 配对向导（命令行；也可用图形设置页配对） |
| `-Tray` | 桌面模式但不自动打开设置页（仅驻留托盘；与启动时驻留托盘的配置项等价） |
| `-Status` | 只读查看设备、音频端点、配置与运行诊断 |
| `-RestoreAudio` | 恢复上次保存的默认录音设备 |
| `-Probe` | 探测可用的虚拟声卡回环（需要 ffmpeg） |
| `-Clipboard` | 仅运行手机 ↔ 电脑剪贴板双向同步（不采集麦克风，可单独常驻） |
| `-NoClipboard` | 本次借麦会话不启动剪贴板同步（也可在 `config.json` 设 `ClipboardSync=false`） |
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
- 部分 Android 厂商系统在锁屏/解锁时会重启 adbd，导致无线 ADB 短暂断开；程序默认会等待设备重连并自动重启音频采集（以及剪贴板同步）。剪贴板独立运行，本地错误只影响自身并有限重试，不影响麦克风采音；若剪贴板的 ADB 传输或控制连接断开，则与麦克风断开共用同一次设备重连。重连只针对断开前的那台设备：无线优先通过 mDNS 发现新端口，保存的旧地址会在 mDNS 工作约 5 秒后以每 8 秒一次低频兜底（不遍历已保存设备列表）；候选连接后需通过带短超时的 `getprop` 身份校验才会恢复，不会误绑其他手机；在连接页点击「断开所有」或切换设备会立即取消等待重连。
- 程序只修改默认录音设备，不修改系统默认播放设备；退出时会把默认录音恢复为运行前的设备。
- 手动调用 `scrcpy\adb.exe` 时请设置 `ANDROID_ADB_SERVER_PORT=15037` 和 `ADB_MDNS_AUTO_CONNECT=0`，避免影响或连接到其他 ADB server。其中 `ADB_MDNS_AUTO_CONNECT=0` 仅禁止 ADB server 自动连接 mDNS 发现的设备，不会禁用显式执行 `adb mdns services` 查询；程序仍会在保存地址连接失败或重连时通过该命令寻找同一 IP 的新端口。

## 许可与致谢

本项目源码、构建脚本和启动脚本基于 [Apache License 2.0](LICENSE) 发布。

音频采集基于 [Genymobile/scrcpy](https://github.com/Genymobile/scrcpy)：

- Copyright (C) 2018 Genymobile
- Copyright (C) 2018-2026 Romain Vimont
- 许可：Apache License 2.0，scrcpy 的许可文本随包保存在 `scrcpy\LICENSE.txt`

`scrcpy\` 目录随仓库提供，分发时请保留其中的原始许可文件。Go 依赖 `golang.org/x/sys` 使用 BSD-3-Clause 许可，设置页使用 [Wails v3](https://github.com/wailsapp/wails)（MIT 许可），版权、许可与专利声明见 [Docs/第三方许可.md](Docs/第三方许可.md)。

Copyright 2026 BorrowMic contributors