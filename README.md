# BorrowMic（借麦）

BorrowMic（借麦）是一个运行在 Windows 上的本地工具，可以把 Android 11+ 手机当作电脑麦克风使用，并支持手机与电脑之间的纯文本剪贴板双向同步。手机端无需安装 App，也不依赖浏览器或扫码页面；支持 USB 有线和局域网无线 ADB 连接，适合在会议、录音、直播等场景把手机当作临时麦克风，并在电脑与手机之间快速传递文本。

## 2.0.0 版本重要提示

- **启动方式变化（不兼容 1.x）**：从 2.0.0 起，直接运行 `BorrowMic.exe`（不带任何参数）不再进入旧版命令行交互模式，而是启动无窗口常驻后台、系统托盘并默认打开图形设置页；关闭设置页不会退出后台，需右键托盘图标选择“退出”。旧版命令行交互模式仅在使用显式运行参数时保留（见《使用说明》附录）。
- **新增组件与依赖**：新增设置页程序 `BorrowMicUI.exe`（Wails v3 + WebView2），必须与 `BorrowMic.exe` 放在同一目录；系统需要已安装 Microsoft Edge WebView2 Runtime。
- **设置页依赖后台运行**：`BorrowMicUI.exe` 启动时会检查 `BorrowMic.exe` 后台，后台未运行则直接退出；请先运行 `BorrowMic.exe`（默认自动打开设置页），不要单独启动 `BorrowMicUI.exe` 进行配对或保存配置。
- **配置自动迁移**：首次运行 2.0.0 时，会把旧版 `config.json` 中的 `LastWirelessAddress` / `LastSerial` 自动补录为“已保存手机”，其余设置保持不变。
- 从 1.x 升级前请先从托盘退出旧版后台，再替换为新版的两个 exe。

## 功能特点

- 手机端 0 安装、无需 root，不依赖浏览器或扫码页面。
- 支持 USB 有线 ADB 和局域网无线 ADB；无线设备可配对、保存、切换、删除，断线后可自动等待重连。
- 手机 ↔ 电脑双向剪贴板同步（纯文本，仅在手机亮屏并解锁时可用）；默认随借麦启动，可在设置页「功能」或 `config.json` 的 `ClipboardSync` 关闭。
- 使用目录内便携版 scrcpy 采集音频，电脑端自带 `adb.exe`，不依赖系统全局 ADB。
- 复用本机已有虚拟声卡：优先 `Steam Streaming Microphone`，其次 `VB-CABLE`；两者都不存在时会提示安装 VB-CABLE。运行期间只临时切换默认录音，退出时恢复原默认录音，不修改系统默认播放。
- 常驻系统托盘并提供图形设置页：
  - 「连接」：显示本地保存的无线设备（当前后台会话使用的那台标在线/使用中，其余默认离线，不逐个探测）和实时查询到的 USB 设备；每台可点击「连接」切换，顶部有「断开所有」按钮（连接规则说明收在「手机连接」标题旁的 `?` 按钮中，点击展开）。当「功能」页将所有功能全部关闭时，所有设备的「连接」按钮禁用，「断开所有」按钮仍可用于清理无线连接。
  - 「功能」：开关麦克风、剪贴板同步与“启动时仅驻留托盘”；点「保存」后前两项热生效，启动方式下次生效。
  - 「日志」：后台在内存中保留最近日志，打开本页时才加载并增量刷新。
  - 设置窗口为无边框深色现代界面（深紫底 + 蓝紫渐变主色），渐变背景直通窗口顶部的紧凑品牌顶栏；顶栏可拖动、双击可最大化/还原，版本号以普通文字紧邻左上角“借麦设置”标题，右上角提供最小化、最大化/还原、关闭按钮，后台失联时才显示“后台已断开”警示标签。默认约 980×720，可自由拖动边缘调整大小，并会记住上次关闭时的窗口尺寸、位置与最大化状态；托盘图标、窗口图标与设置页左上角品牌图统一为蓝紫渐变圆角徽章 + 白色麦克风与声波。
- 关闭设置页后后台与系统托盘继续运行；默认启动时打开设置页，双击托盘图标、右键“打开设置”或再次双击 `BorrowMic.exe` 可重新打开。正常退出或强制关闭时，通过 Windows Job Object 自动结束 scrcpy 和本工具专用 ADB server。

## 怎么用

### 1. 获取程序

从 [Releases](https://github.com/dogchild/BorrowMic/releases) 下载便携包（推荐，已包含两个 exe、scrcpy 与文档），或分别下载 `BorrowMic.exe` 和 `BorrowMicUI.exe` 并放在同一目录。仓库已包含 scrcpy 便携包（位于 `scrcpy\`）；也可以按下方「构建」从源码构建。

### 2. 启动与退出

双击 `BorrowMic.exe`，程序默认打开图形设置页，同时在系统托盘常驻后台，不显示命令行窗口。

`BorrowMicUI.exe` 是后台的设置界面，必须在 `BorrowMic.exe` 运行时才能启动；直接双击 `BorrowMicUI.exe` 时若未检测到后台进程会直接退出。

关闭设置窗口只退出设置页并释放 WebView2，后台采音/剪贴板与托盘继续运行；如需再次打开设置页，可双击托盘图标、右键托盘图标选择“打开设置”或再次双击 `BorrowMic.exe`。退出后台请右键托盘图标选择“退出”。

### 3. 连接手机

- **USB（推荐）**：用支持数据传输的 USB 线连接电脑，在手机上开启“USB 调试”并勾选“始终允许 USB 调试”后确认。USB 设备插上后会实时显示在连接页，点击该设备的「连接」即可开始使用。
- **无线**：手机和电脑连接同一 Wi-Fi，打开手机的“无线调试”，在设置页「连接」标签点击「配对新手机」，按手机弹窗填写配对地址和 6 位配对码。配对成功或后台成功连接过的无线手机会自动保存到本地列表，之后可在连接页点击该设备的「连接」指定使用，或设为默认/删除（删除前在应用内确认并展示型号、序列号与连接地址）；连接另一台设备会自动停止当前会话并切换。若 mDNS 自动发现没有连上，按提示填写手机“无线调试”主页显示的连接地址（不是配对端口）。

连接成功后，打开会议或录音软件，选择虚拟声卡对应的录音设备：使用 Steam 时通常为 `麦克风 (Steam Streaming Microphone)`，使用 VB-CABLE 时为 `CABLE Output (VB-Audio Virtual Cable)`。扬声器保持使用耳机或真实扬声器，不要选择虚拟声卡的播放端，否则会形成回声。

在「功能」页可开关麦克风与剪贴板同步，点「保存」后立即热生效。点击连接页顶部「断开所有」会停止当前会话并断开无线 ADB，本次运行不再自动重连（重启或手动点「连接」恢复）。异常退出后可双击 `恢复默认音频设备.cmd` 恢复默认录音。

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

虚拟声卡是必要环节：scrcpy 只能把声音输出到 Windows 播放端点，需要借助虚拟回环设备把声音送进麦克风输入。程序运行期间不会修改系统默认播放设备，只临时切换默认录音，并把 scrcpy 的输出按应用路由到虚拟声卡。剪贴板同步则复用 scrcpy-server 的独立控制通道，在电脑与手机之间传输纯文本。

## 环境要求

- Windows 10/11 x64（需要 Microsoft Edge WebView2 Runtime；Windows 11 自带，Windows 10 通常已随 Edge 安装，缺失时可从微软官网安装 Evergreen Runtime）
- Android 11（SDK 30）及以上，手机开启“开发者选项”和“USB 调试”
- scrcpy Windows x64 便携版（已随仓库提供在 `scrcpy\`）
- 虚拟声卡端点：优先使用已有的 `Steam Streaming Microphone`，没有时使用 `VB-CABLE`；两者都不存在时请自行安装 [VB-CABLE](https://vb-audio.com/Cable/)
- 从源码构建需要 Go 1.27.5 或更高版本（运行已构建的程序不需要安装 Go）

## 构建

在项目根目录执行：

```powershell
.\build.ps1
```

构建产物为根目录下的 `BorrowMic.exe` 和 `BorrowMicUI.exe`（不纳入 Git），两者需放在同一目录。仅在修改设置页后端接口（`internal/settings` 或 `cmd/borrowmic-ui/service.go` 暴露的方法）后，需要重新生成前端 JS 绑定：

```powershell
wails3 generate bindings -b -d cmd/borrowmic-ui/web/bindings ./cmd/borrowmic-ui
```

## 注意事项

- 剪贴板同步只同步纯文本，且仅在手机亮屏并解锁时双向同步；锁屏/息屏时两个方向都不同步（原版 scrcpy 同样如此），这不是故障。
- 部分厂商系统在使用剪贴板同步等控制通道功能时，可能还要求打开“USB 调试（安全设置）”。
- 部分 Android 厂商系统在锁屏/解锁时会重启 adbd，导致无线 ADB 短暂断开；程序默认等待并只重连断开前的那台设备，总等待时间约 60 秒，细节见《使用说明》。
- USB 设备需要点击「连接」后才会使用；当麦克风和剪贴板同步全部关闭时，所有设备的「连接」按钮会禁用，「配对新手机」和「断开所有」仍可用。
- 程序只修改默认录音设备，不修改系统默认播放设备；退出时恢复运行前的默认录音。若异常退出，可运行 `恢复默认音频设备.cmd`。

## 文档

- [使用说明](Docs/使用说明.md)：安装、连接、设置页、工作原理、故障排查与卸载；附录含排障用高级参数
- [第三方许可](Docs/第三方许可.md)：`golang.org/x/sys` 与 Wails v3（MIT）的版权与许可声明

## 许可与致谢

本项目源码、构建脚本和启动脚本基于 [Apache License 2.0](LICENSE) 发布。

音频采集基于 [Genymobile/scrcpy](https://github.com/Genymobile/scrcpy)：

- Copyright (C) 2018 Genymobile
- Copyright (C) 2018-2026 Romain Vimont
- 许可：Apache License 2.0，scrcpy 的许可文本随包保存在 `scrcpy\LICENSE.txt`

`scrcpy\` 目录随仓库提供，分发时请保留其中的原始许可文件。Go 依赖 `golang.org/x/sys` 使用 BSD-3-Clause 许可，设置页使用 [Wails v3](https://github.com/wailsapp/wails)（MIT 许可），版权、许可与专利声明见 [Docs/第三方许可.md](Docs/第三方许可.md)。

Copyright 2026 BorrowMic contributors