# AGENTS.md

本文件供在此仓库工作的 AI 编程代理阅读。项目介绍见 `README.md`，完整使用说明见 `Docs/使用说明.md`。保持本文件简短，只记录会影响实现决策的项目地图、约束和验证方法；不写过程性状态、单台测试机细节或完整函数清单。

## 项目定位

BorrowMic（借麦）是把 Android 11+ 手机当作 Windows 电脑麦克风的本地工具，并支持电脑端发起的剪贴板同步与文件互传：

- 手机端不安装 App、不使用浏览器或扫码页面；通过 `scrcpy\` 中的 scrcpy 便携版（含 `adb.exe`、`scrcpy-server`）临时启动服务端，以 shell 身份调用 Android `AudioRecord` 采集音频。
- 电脑端是两个 Windows x64 图形子系统程序（`CGO_ENABLED=0`，无看门狗）：`BorrowMic.exe` 是纯 Go 无窗口常驻后台（采音/剪贴板/文件互传与系统托盘合一，不 import Wails）；`BorrowMicUI.exe` 是按需启动的 Wails v3 + WebView2 多 Tab 设置页，关闭窗口即退出并释放 WebView2；启动时必须先通过后台日志桥确认 `BorrowMic.exe` 正在运行，后台未运行直接以退出码 1 退出。两者必须同目录。
- 无参数运行 `BorrowMic.exe` 进入桌面模式：单实例互斥量 `Local\BorrowMicTray`（已有实例时打开设置页并退出，`-Tray` 时只退出），默认打开设置页；`StartInTray=true` 或 `-Tray` 时只驻留托盘。关闭设置页后后台继续运行（进行中的文件传输继续）；桌面模式唯一正常退出方式是托盘右键“退出”（先 `WM_CLOSE` 设置窗口，再取消后台会话与文件传输、恢复默认录音、关闭 ADB server/Job、释放会话锁并删除日志桥文件）。正常退出不调用 `adb disconnect`，由专用 ADB server 关闭自然断开无线连接。
- `-Tray` 强制桌面模式且不显示设置页；`Validate` 会拒绝它与 `-Pair`/`-Probe`/`-Status`/`-RestoreAudio`/`-Clipboard`/`-NoClipboard`/`-ScreenOff`/`-KeepAwake`/`-NoSwitchDefault`/`-Address`/`-Serial` 同用，但允许它与 `-Mode`/`-Source`/`-Codec`/`-BitRate`/`-BufferMs`/`-WaitSec`/`-ReconnectSec` 同用（校验不报错，`IsDesktop` 直接进入桌面模式并忽略这些参数）。除桌面模式外，显式运行参数（`-Mode`/`-Serial`/`-Address`/`-Source`/`-Codec`/`-BitRate`/`-BufferMs`/`-WaitSec`/`-ReconnectSec`/`-Pair`/`-Probe`/`-Status`/`-RestoreAudio`/`-Clipboard`/`-NoClipboard`/`-ScreenOff`/`-KeepAwake`/`-NoSwitchDefault`/`-Help`）保留命令行控制台行为，不拉起设置页；`--version`/`-version`/`/version`/`-v`/`--v`（不区分大小写，仅首个参数生效，由 `cmd/borrowmic/main.go` 的 `isVersionArg` 提前识别）输出版本号后退出；`-PauseOnError` 不改变模式。模式判定以 `internal/cli/options.go` 的 `IsDesktop` 为准：它按选项值是否偏离默认值判断，只传与默认值相同的参数（如 `-Mode Auto`、`-Source mic`）或仅 `-PauseOnError` 仍进入桌面模式。
- 桌面模式采用“统一设备会话层 + 功能控制器”编排：`desktopSessionManager` 负责命令循环、快照与期望开关；`device_session.go` 负责连接、落档、SDK 校验、`WaitDeviceReconnect` 与手动断开清理，不引用具体功能；`feature_runtime.go` 为 `mic`/`clipboard`/`file` 维护期望/绑定状态与设备代次，同一功能新代次等旧代次清理完再启动，不同功能互不等待；`feature_mic.go`/`feature_clipboard.go` 是独立 worker，`feature_file.go` 的 `fileTransferWorker` 每 2 秒检查一次开关状态：麦克风或剪贴板任一开启时跳过 `adb devices`（由 scrcpy/clipbridge 感知断线），仅两者都关闭时才执行 `adb devices` 心跳，连续 2 次未发现目标设备（约 4 秒）触发统一重连；文件传输本身由 `desktopSessionManager.transfer`（`filetransfer.Manager`）在收到请求时按需执行，空闲时不跑任何传输子进程。设备 `ready` 后统一绑定并递增设备代次，旧代次事件丢弃；任一功能 `DeviceLost` 只触发一次统一重连（立即解绑全部功能）；单功能 `Fatal` 只标记该功能不可用，没有任何可运行功能时会话才回到 `idle`。热开启缺少 scrcpy/虚拟声卡/scrcpy-server 只拒绝该次热更新，不影响当前运行功能。状态为 `idle`/`connecting`/`running`/`reconnecting`/`disconnected`，经 `internal/uibridge` 暴露。
- 手动「断开所有」/切换目标先有界等待功能清理（最多 5 秒），再执行无参数 `adb disconnect`、停止旧 scrcpy/剪贴板/进行中的文件传输并恢复默认录音；本次运行抑制自动重连（仅内存，不持久化）。USB 不受 `adb disconnect` 影响，USB 会话停止后仍显示在 ADB 列表但不再采音。会话自然失败且已有目标、或手动切换/断开清理时调用 `adb disconnect`；正常托盘退出不调用。`-Clipboard` 纯命令行分支不参与桌面编排。
- 设置页多 Tab（从左到右：连接 / 文件互传 / 功能 / 日志）：
  - 「连接」：`config.PairedDevices` 已保存无线手机在打开时先由 `GetSavedState` 读取本地配置与存档立即渲染（不查询 ADB；旧版记录迁移见下），仅当前后台会话使用的那台标“在线/使用中”，其余默认离线；后台存活时 `GetState` 再实时查询 USB 设备并追加（USB 缓存 getprop，不落盘、不提供删除，拔出即消失）；未存档的在线无线不得混入。旧版只有 `LastWirelessAddress/LastSerial` 的记录由 `adb.EnsureLegacyWirelessSaved` 迁移。任何无线连接成功先落档再检查 SDK/虚拟声卡：自动/手动连接与重连经 `saveConnectedDevice`/`adb.RecordWirelessConnection`，配对经 `adb.SavePairedResult`（CLI `-Pair` 的 `InvokeWirelessPair` 与设置页 `finishConnectJob`）；USB 不保存。顶部有会话状态与全局「断开所有」；无线行提供「连接」「设为默认」「删除」，USB 行只有「连接」，不提供行内断开；活跃/连接中/重连中的设备禁止重复连接和删除。点击「连接」是一键切换：停止当前会话、无参数 `adb disconnect`、只连接目标（无线只查这一条存档记录，身份校验失败时清理不匹配候选；USB 只按当前在线设备校验序列号）。连接页只在连接 Tab 可见且窗口前台（`document.hasFocus()` 且未隐藏）时每 1.5 秒静默刷新，切走/失焦/隐藏即停；状态/设备 JSON 无变化跳过 DOM 重绘（设备列表另有独立 JSON 键跳过重建）。
  - 「文件互传」：上方「推送到手机」、下方「从手机拉取」与独立「传输进度」卡片。文件互传未开启/未生效/后台断开（`!fileFeatureActive()`）时，页内所有文件、文件夹与目录选择入口都必须禁用并拦截事件：选择文件/选择文件夹、独立拖入区域、手机目录浏览、快捷手机目录、更改电脑存放目录、清空以及选择列表的目录展开/重试/移除；`transfer:files-dropped` 事件也须拒绝加入并提示，不能只禁用“开始传输”。仅当后台存活且 `fileTransfer && appliedFileTransfer` 时才允许选择本机/手机文件目录，且浏览手机目录与开始传输还要求 `session.state=="running"`。默认手机目标 `/sdcard/Download`，提供 `Download`/`Pictures`/`Movies` 三个快捷目录（不做 DCIM 快捷项但可浏览），可打开手机目录模态逐级选择；选择或确认新目录后调用 `UIService.SavePushRemoteDir` 写入 `config.LastPushRemoteDir`，下次打开从 `State.pushRemoteDir` 恢复。拉取电脑存放目录默认由 `GetDefaultDownloadDir` 读取当前 Windows 已配置的下载已知文件夹（支持用户重定向，禁止传 `KF_FLAG_DEFAULT_PATH`），用户更改目录后调用 `UIService.SavePullLocalDir` 写入 `config.LastPullLocalDir`，下次打开从 `State.pullLocalDir` 恢复并优先于系统默认；轮询状态不得覆盖用户在本页刚改过/尚未保存完成的目录（用 touched 标记）。推送区支持点击/拖入（Wails `EnableFileDrop` + `transfer:files-dropped` 事件），仅电脑端发起；不自动媒体扫描、不提示改目录、不自动归档。推送/拉取选择列表为可展开目录树：顶层项保留“×”移除，目录行首次展开才按需读取单层并缓存（push 用 `UIService.ListLocalDir`，pull 复用 `ListPhoneDir`），支持递归展开/折叠、加载与失败重试、展开后显示直接子项数量；直接拖入/多选的任意数量文件全部作为顶层行展示，列表顶部显示已选数量；列表固定高度 + 虚拟滚动，只渲染可视行及上下各 3 行缓冲（约 20 行），手机目录弹窗复用同一虚拟滚动，不截断 2000 项；路径/名称/错误只用 `textContent`。顶部横幅在文件互传关闭/未生效/后台断开时显示对应警告（关闭态为“文件互传已关闭。请先到「功能」页开启「文件互传」并保存。”），开启并生效后不得隐藏，需常显“不建议一次传输大量文件：传输使用 adb，不支持断点续传。”（未连接手机时同时提示先连接）；传输进度卡片底部不显示速度/后台说明，文件互传页底部说明固定为“关闭设置页面传输在后台继续，不会中断。”；推送卡片警告固定为“同名文件会直接覆盖且无法撤销”，不提示媒体库扫描或相册时间线。拉取遇本地同名自动重命名且不覆盖，推送保持直接覆盖，UI 文案与 toast 同步体现；运行中禁用两个开始按钮，显示进度/速度/耗时并可取消。
  - 「功能」：`MicEnabled` 默认 `true`、`ClipboardSync` 默认 `true`、`FileTransfer` 默认 `false`、`StartInTray` 默认 `false`；使用本地草稿 + 「保存」统一调用四参 `SaveFeatures(micEnabled, clipboardSync, fileTransfer, startInTray)` 落盘并热应用（`StartInTray` 下次启动生效）；勾选不写配置，刷新状态不得覆盖未保存草稿。底部说明固定为“关闭设置窗口只会释放界面资源，不会停止功能使用；后台继续驻留托盘。”
  - 「日志」：后台从启动起写入内存环形缓冲（最近 2000 行），仅切到日志 Tab 时调用 `GetLogs(since)` 全量补齐并每 1.5 秒增量拉取，切走/隐藏/关闭即停；日志文本只能用 `textContent`，不得用 `innerHTML`。
- 所有功能（`MicEnabled`/`ClipboardSync`/`FileTransfer`）都关闭时启动，后台仍驻留托盘，不抢会话锁/不起 ADB server，直到保存开启至少一项才延迟初始化并自动连接；运行中热关闭全部功能会停止会话并恢复默认录音，但不自动执行用户式 `adb disconnect`。此时前端禁用所有设备行「连接」（含 USB），后端 `RequestConnect` 仍拒绝，`RequestDisconnect` 允许并由「断开所有」清理残留无线；启动全关且从未初始化专用 ADB server 时，若没有现成 15037 server 则跳过 `adb disconnect`，避免临时拉起无人纳管的 server。
- 后台日志经 `internal/uibridge` 提供：环形缓冲 + 仅监听 `127.0.0.1` 随机端口和随机 token 的 HTTP（`/api/ping`、`/api/logs?since=` 及 `/api/session`、`/api/connect`、`/api/disconnect`、`/api/features`、`/api/transfer`、`/api/transfer/start`、`/api/transfer/cancel` 控制端点），发现文件 `bin\ui-bridge.json` 带随机 `instance`，后台重启后前端据此重置游标并全量拉取；`console.NewLogOnly` 不写控制台，仅转发日志行。
- 设置页窗口状态（正常尺寸、位置与最大化标记，DIP 坐标）保存在 `config.json` 的 `WindowPlacement`，仅由 `BorrowMicUI.exe` 在移动/缩放防抖结束、关闭窗口和 `wailsApp.Run()` 返回后通过 `config.Update` 写入；后台与 `-Status` 只读保留该字段。无记录时默认 980×720 居中，恢复时按当前屏幕工作区夹取并就近迁移屏幕，最小 720×500；最大化时保留正常尺寸，最小化不覆盖正常尺寸。
- 设置页为无边框窗口（`WebviewWindowOptions.Frameless=true`）：顶部紧凑顶栏经 `--wails-draggable: drag` 拖动并用 `dblclick` 切换最大化，窗口控制按钮区标记 `--wails-draggable: no-drag`；顶栏左侧主标题固定为“借麦 BorrowMic”（英文 `BorrowMic` 紧随中文标题），右侧稍间隔后以普通文字显示版本号，副标题固定为“把手机当作电脑麦克风 · 剪贴板同步 · 文件互传”；最小化/最大化/关闭按钮经 `/wails/runtime.js` 的 `Window` 调用，关闭必须走 `Window.Close()` 以保留 `WindowClosing` 钩子抓取窗口状态，最大化图标通过 `common:WindowMaximise` 等窗口事件同步。不得改回原生标题栏或绕过 `WindowClosing` 直接退出。启动需要恢复最大化时不得使用 `StartState=WindowStateMaximised`（Wails v3.1 会在最大化后再按 `InitialPosition` 调 `setPosition`，把最大化窗口挪到 (X,Y) 导致错位）：改以 `Hidden=true` 按恢复位置创建，由前端在首屏数据 `render()` 后调用 `UIService.NotifyWindowReady` 触发 `Maximise()` → `Show()` → `Arm()`，并保留 2.5 秒超时兜底显示；不得改回在 `WindowRuntimeReady` 或 `WebViewNavigationCompleted` 时立即显示（导航/运行时就绪时首屏数据尚未渲染，会先露出空白背景）。
- 支持 USB 与局域网无线 ADB；复用本机已有虚拟声卡（优先 `Steam Streaming Microphone`，其次 `VB-CABLE`），不安装驱动；两者都不存在时提示自行安装 VB-CABLE。正常采音期间只临时切换默认录音（Capture），不修改默认播放（Render）；`-Probe` 例外，会临时把 Render[0]/Render[1] 切到虚拟播放端并在结束后恢复；把 `scrcpy.exe` 输出按应用路由到虚拟输出端，退出恢复原默认录音。
- 剪贴板同步：默认随借麦启动；可用 `-Clipboard` 单独运行（命令行）、`-NoClipboard`（命令行本次关闭）、设置页「功能」或 `config.json` 的 `ClipboardSync=false` 关闭；仅在手机亮屏并解锁时双向可用，锁屏/息屏两个方向均不支持。
- 启动入口：`BorrowMic.exe`；`启动无线ADB配对.cmd`、`恢复默认音频设备.cmd` 分别对应 `-Pair`、`-RestoreAudio`，通过 `%~dp0` 定位同目录 exe。出错暂停 `-PauseOnError` 默认开启，`-PauseOnError=false` 关闭（包括参数解析错误路径）。

## 技术栈与目录

Go 1.27.5，模块 `borrowmic`。后台仅依赖标准库 + `golang.org/x/sys`，不引用 Wails；设置页额外直接依赖 `github.com/wailsapp/wails/v3 v3.1.0`（及 `coder/websocket`、`purego`、`go-ole`、`godbus`、`x/term` 等间接依赖）。Windows 集成使用 Go 系统调用、COM 和 WinRT；子进程清理用 Job Object；两个 exe 均 `CGO_ENABLED=0`。

| 路径 | 职责 |
| --- | --- |
| `cmd/borrowmic/` | 程序入口、版本输出、解析参数和出错暂停 |
| `cmd/borrowmic-ui/` | Wails v3 设置页入口、`UIService` 包装、嵌入 `web/` 静态资源与生成的 `web/bindings/` |
| `internal/cli/` | 参数定义、校验、桌面模式判定与 Usage |
| `internal/config/` | `config.json` 读写、兼容旧字段、原子保存与损坏备份 |
| `internal/console/` | 控制台 Unicode 输出（`WriteConsoleW`）、桌面日志转发（`NewLogOnly`） |
| `internal/win/` | 进程/端口查询、COM 辅助、Job Object、挂起创建子进程与逐行输出 |
| `internal/audio/` | 音频端点发现、默认录音备份/切换/恢复、按应用输出路由、ffmpeg 回环探测 |
| `internal/winclip/` | Windows 剪贴板纯文本读写与序列号轮询 |
| `internal/clipbridge/` | 独立剪贴板 scrcpy-server 控制通道、协议编解码与双向同步循环 |
| `internal/filetransfer/` | 单任务文件互传管理器：先枚举全部文件并预建目录，再逐文件显式传完整源/目标路径（`push -Z <本地文件> <手机文件>` 同名覆盖、`pull -a -Z <手机文件> <电脑文件>` 本地同名自动重命名）；规避 Windows 版 adb 中文 basename 截断，含参数构造、进度/部分完成汇总、取消与单任务互斥 |
| `internal/adb/` | 专用 ADB server 生命周期、设备发现、mDNS、配对、无线存档与重连身份校验（`SetEnv` 设置 `ADB_BURST_MODE=1`） |
| `internal/scrcpy/` | scrcpy 参数、启动、警告过滤、按应用路由轮询与退出码传递 |
| `internal/session/` | `bin\session.lock` 原子抢锁、失效锁清理与会话识别 |
| `internal/settings/` | 设置页后端（配置合并更新、已保存手机与在线状态、会话快照/控制转发、异步配对/连接、日志读取、文件传输转发与本地 `ListLocalDir`/手机目录浏览（`ls -1p` 完整解析不截断）、默认下载目录、退出清理临时 ADB server），不依赖 Wails |
| `internal/uibridge/` | 后台日志环形缓冲、本机回环 HTTP 桥（日志/会话/功能/文件传输控制端点与实例标识）与发现文件读写 |
| `internal/tray/` | 纯 Go Windows 托盘（隐藏窗口 + `Shell_NotifyIconW`）、单实例互斥量、拉起并优雅关闭设置窗口 |
| `internal/brandicon/` | 内嵌图标资源（`icon.png`/`tray.png`/`icon.ico`） |
| `internal/app/` | 无窗口桌面后台、`desktopSessionManager`、设备会话层与功能控制器，`-Clipboard`/`-Pair`/`-Tray`/`-Status`/`-RestoreAudio`/`-Probe` 分支、状态页与清理 |
| `scripts/` | 发布打包脚本与 scrcpy 官方包版本/校验清单 |

`scrcpy/` 是随仓库固定提供的上游 Windows x64 便携包，保持原样，升级时整体替换并同步 `scripts/scrcpy.lock.json`。运行/构建产物不纳入 Git：`BorrowMic.exe`、`BorrowMicUI.exe`、`bin/`、`config.json`、`dist/`。`build.ps1` 以 `-H windowsgui` 构建 `BorrowMic.exe`、以 `-tags production -H windowsgui` 构建 `BorrowMicUI.exe`，并恢复当前终端 Go 环境变量；显式 CLI 模式通过 `console.EnsureConsole` 附加父控制台并补齐标准句柄（stdout 为管道/文件时不替换）。`scripts/package-release.ps1` 负责本地与 CI 共用打包，便携包和发布资产需同时包含两个 exe。`cmd/borrowmic-ui/web/` 是无构建步骤的静态页面，JS 绑定由 Wails v3 CLI 生成并提交。

## 核心流程

1. 抢 `bin\session.lock`，清理残留 scrcpy/adb shell；如有残留 `bin\audio-state.json` 先恢复默认录音。
2. 初始化专用 15037 ADB server（关闭 mDNS 自动连接），校验/更新 `bin\adb-server.json` 并纳入独立 Job。
3. 解析设备：Auto 优先 USB（USB 不参与无线健康探测）。无线启动自动连接先 `getprop` 校验已有无线在线设备健康与存档身份，否则 mDNS 优先、旧保存地址低频兜底；要求 Android SDK ≥30。细节见“常见坑”。
4. 查找虚拟声卡，备份默认录音、切换 Capture 角色 0/1/2 并轮询校验；失败按约束回滚。
5. 挂起创建 `scrcpy.exe`，纳入独立 Job 后恢复运行；按应用路由输出；处理断线自动重连。
6. 剪贴板复用同一 `scrcpy\scrcpy-server` 另起仅控制通道实例（独立设备 jar `/data/local/tmp/borrowmic-clipboard.jar`、独立 `adb reverse` 与独立 Job）：桌面由剪贴板功能控制器按需启停，CLI 用 `clipboardRunner`/`-Clipboard`；断线重连按新设备代次重启。本地错误只影响自身，传输/控制连接/服务端意外退出归为 `DeviceLost` 参与统一重连。
7. 文件互传在后台收到 `StartTransfer` 后先枚举全部文件并预建目录，再逐文件执行 `adb -s <serial> push -Z <本地完整文件> <手机完整目标文件>`（同名直接覆盖）或 `adb -s <serial> pull -a -Z <手机完整文件> <电脑最终完整文件>`（远端用 `adb shell` 判断/枚举，本地 `os.MkdirAll` 自建目录，本地同名自动重命名不覆盖）；严格单任务，取消/切换/断开会话/关闭开关/退出取消并回收子进程；不执行媒体扫描或归档。
8. 桌面模式由 `desktopSessionManager` 编排设备层与功能层；退出恢复默认录音并校验，关闭 ADB server Job，释放锁；强关由 Windows 关闭 Job 句柄清理。

桌面启动：`runDesktop` 抢单实例互斥 → 加载配置并迁移旧无线存档 → 构造 `desktopSessionManager` → `uibridge.StartWithControl` 启日志桥并后台运行会话循环 → 主线程运行托盘消息循环（托盘拉起 `BorrowMicUI.exe` 前日志桥已就绪）；`tray.Run(uiPath, cleanup)` 退出时先关闭设置窗口，再取消会话与文件传输并等待清理（恢复音频、关 Job、释放锁），最后关闭日志桥并删除 `bin\ui-bridge.json`。`runWithConsole` 不自动拉起托盘。

配置统一走 `config.Update`（命名互斥量 `Local\BorrowMicConfig` + 原子保存），主程序合并 `LastSerial`/`LastMode`/`LastWirelessAddress` 并在无线连接/重连成功时写入 `PairedDevices`（先落档再检查 SDK/虚拟声卡，USB 不保存），设置页只改功能开关、`PairedDevices`/默认地址、`LastPushRemoteDir`/`LastPullLocalDir` 与 `WindowPlacement`，CLI `-Pair` 只合并配对结果，避免整份覆盖。旧版只有 `LastWirelessAddress/LastSerial` 的记录经 `adb.EnsureLegacyWirelessSaved` 迁移为地址型 `PairedDevices`。

`-Pair`/`-Status`/`-RestoreAudio`/`-Probe`/`-Clipboard` 是独立命令行分支，不启动桌面后台；`-Status` 保持只读并输出 `ClipboardSync`、`MicEnabled`、`FileTransfer` 与 `PairedDevices` 数量；`-Probe` 临时切换默认播放并恢复；`-RestoreAudio` 清理失效锁并恢复音频。

## 必须保持的约束

- 不得引入需要手机安装 App、浏览器或扫码页面的方案；只使用 `scrcpy\` 内 `scrcpy.exe` 和 `adb.exe`，不依赖全局 adb，不安装驱动/全局命令/修改系统音频端点列表。
- `scrcpy\` 保持上游官方包原样（含 `LICENSE.txt`）；升级整体替换并同步 `scripts/scrcpy.lock.json` 的版本、文件名、URL、SHA-256。
- 启动脚本只用 CMD + `%~dp0` 相对路径，不引入绝对路径 `.lnk`。
- 虚拟声卡只保留 `Steam Streaming Microphone`（优先）和 `VB-CABLE`（次选），不引入第三方虚拟声卡；都不存在时启动、`-Status`、`-Probe` 都提示安装 VB-CABLE。
- 专用 ADB server 使用 `ANDROID_ADB_SERVER_PORT=15037`、`ADB_MDNS_AUTO_CONNECT=0` 和 `ADB_BURST_MODE=1`；只操作 15037，绝不触碰 5037 的其他 server。
- 不引入看门狗或 `targetSerial`；仅手动「断开所有」/切换/会话自然失败清理时调用无参数 `adb disconnect`；正常退出和取消等待不调用；USB 防双采由单活动会话停止旧 scrcpy/剪贴板保证。
- scrcpy 与 ADB server 各用独立 `KILL_ON_JOB_CLOSE` Job，不共用；scrcpy 必须挂起创建、纳入 Job 后再恢复主线程；纳管失败继续运行但明确告警。
- 音频正常使用只改默认录音（Capture 0/1/2），不改默认播放；唯一例外是 `-Probe`（临时切换 Render[0]/Render[1] 到虚拟播放端，测试结束或失败时恢复），`RestoreAudioDefaults` 也会恢复旧备份中记录的 Render 项；`bin\audio-state.json` 原子写入，恢复失败保留备份；`SwitchAudioToVirtual` 已写备份后任一步失败必须自动回滚，回滚也失败则保留备份并报错，由调用方/退出清理重试。
- `bin\adb-server.json` 与 `config.json` 原子写入；`config.Load` 负责损坏备份；`-Status` 用只读加载，不生成 `.corrupt-*` 或修改文件。
- `-Pair` 不重启/关闭 ADB server；地址输入支持空格分隔 IP 与端口并自动补全本机内网 IPv4 前缀；配对后只自动连接与配对地址同 IP 的 mDNS 候选。
- `-Status` 不抢锁、不改音频、不写文件；原本没有 15037 server 且无活动会话时清理查询临时拉起的 server；配置损坏、缺少 scrcpy/adb 或找不到虚拟声卡时退出码 1。
- 剪贴板不得复用采音实例：控制通道 socket 与 `scrcpy.exe` 一对一；剪贴板实例仅控制通道（`video=false audio=false control=true clipboard_autosync=true`）、独立 jar、独立 reverse 与独立 Job，退出清理 reverse 和设备 jar。
- 剪贴板只在亮屏解锁时双向可用；不引入手机 App/输入法/无障碍、root 或常亮锁屏方案，不把锁屏描述为可用；锁屏/息屏时不打印误导性的“电脑 → 手机”成功日志（检测失败或字段缺失时默认保留日志）。
- `config.json` 默认 `ClipboardSync=true`、`MicEnabled=true`、`FileTransfer=false`、`StartInTray=false`；`LastPushRemoteDir` 与 `LastPullLocalDir` 为用户偏好字段（省略/空表示未设置），只由设置页的 `SavePushRemoteDir`/`SavePullLocalDir` 经 `config.Update` 原子写入并与其他字段合并保留；`-NoClipboard` 属于命令行模式，桌面关闭用设置页或 `ClipboardSync=false`；`-Clipboard` 与主会话共用会话锁。
- 文件互传只允许电脑端发起（不引入手机 App/页面），方案 B：空闲时不常驻传输子进程，只在任务开始时在后台按需运行 `adb.exe push/pull`，关闭设置窗口任务继续、重开可恢复；严格单任务（可与采音/剪贴板并行，但同一时间仅一个 push 或 pull）；**push 同名直接覆盖且界面显著提示不可撤销，pull 本地同名自动重命名且不覆盖**（`基名 (1)扩展名`、`基名 (2)扩展名`……，避开本地已有路径、`originalSet` 与批内已分配路径；目录被同名普通文件占用时报错不覆盖）。Windows 版 adb 在目标只写目录时用 basename 推导文件名会截断中文，路径外加双引号不能修复；必须由程序枚举全部文件、预建目录并逐文件显式传完整源路径和目标路径，不依赖 adb 推导文件名或递归创建中文目录。默认不压缩（显式 `-Z`），`pull` 使用 `-a` 保留时间戳，本机随附 `adb push` 无保留时间戳参数、不额外伪造参数，不使用 `--sync`；默认手机目录 `/sdcard/Download`，快捷目录仅 `Download`/`Pictures`/`Movies`（DCIM 可浏览但不做快捷项），拉取默认目录必须通过 `windows.KnownFolderPath(windows.FOLDERID_Downloads, windows.KF_FLAG_DONT_VERIFY)` 读取当前 Windows 用户配置的下载已知文件夹（尊重用户在系统设置中的重定向，禁止加 `KF_FLAG_DEFAULT_PATH` 或写死 `%USERPROFILE%\Downloads`）；上次手机接收目录与用户更改过的电脑存放目录分别持久化到 `LastPushRemoteDir`/`LastPullLocalDir` 并在首屏恢复；文件互传未开启/未生效/后台断开时前端必须禁用并拦截所有文件、文件夹、目录选择与拖入；推送后不自动媒体扫描、不提示改目录、不自动归档；浏览/枚举远端屏蔽 `/sdcard/Android/data` 与 `/sdcard/Android/obb`，不设 2000 项上限，保留空格与中文并校验 Windows 单段文件名（非法字符、保留名、尾随空格/点）；本地 `ListLocalDir` 只列单层且不跟随符号链接；不得越出 `/sdcard` 或允许 `..`/NUL；所有 adb 命令必须有界超时，传输取消须结束子进程并回收。
- 不把单台测试机设备名、探测数值或日期结论写进公开文档；未真机验证不得写成已验证。`README.md` 不引用 `AGENTS.md`；用户可见行为变化同步更新 `README.md` 和 `Docs/使用说明.md`。`README.md` 面向桌面软件用户，不介绍命令行运行方式或参数（构建命令除外）；命令行参数仅作为排障/维护附录写在《使用说明》中，不定位为对外集成接口。新增用户可见功能时，`README.md` 开头简介和「功能特点」必须同步体现新功能（当前简介需覆盖手机麦克风、剪贴板同步与文件互传），开头简介不写两个 exe 的分工或 `BorrowMicUI.exe` 是设置页等实现细节。
- 托盘保持纯 Go，不 import Wails/WebView2；两个 exe 都是 GUI 子系统，无参数桌面模式不创建控制台窗口；拉起 `BorrowMicUI.exe` 不得设置 `HideWindow`/`CREATE_NO_WINDOW`（其 `SW_HIDE` 会让 Wails 窗口隐藏启动）。托盘退出先 `WM_CLOSE` 设置窗口，超时再强杀。`tray.Run` 的隐藏窗口创建、消息循环与销毁必须在 `runtime.LockOSThread` 固定的同一 OS 线程执行，否则 goroutine 迁移会导致托盘右键/退出永久无响应。
- 关闭设置窗口不等于退出后台；不得实现为退出进程。桌面唯一正常退出入口是托盘“退出”；强杀依赖 Job 结束 scrcpy/ADB server，遗留 `bin\audio-state.json` 由下次启动恢复。
- 设置页依赖后台：`cmd/borrowmic-ui/main.go` 必须在创建 Wails/服务前用后台日志桥 `OpenClient` + `Ping` 检查 `BorrowMic.exe` 是否运行，后台未运行直接退出（退出码 1）；不得恢复“单独运行 `BorrowMicUI.exe` 配对/保存配置”的行为或文档口径。前端“功能全关禁用连接”判定使用后台实际生效的 `appliedMicEnabled`/`appliedClipboardSync`/`appliedFileTransfer`，且禁用状态必须纳入设备列表重绘键，避免仅功能变化时按钮状态不刷新。
- Wails v3.1 在 Windows 关闭最后一个窗口时直接 `PostQuitMessage`，不触发 `OnShutdown`；`cmd/borrowmic-ui/main.go` 必须在 `wailsApp.Run()` 返回后显式调用幂等 `svc.Shutdown()`，结束临时拉起的 15037 server。
- 设置页只通过 `cmd/borrowmic-ui/service.go` 的 `UIService` 暴露方法（`GetSavedState`/`GetState`/`SaveFeatures`/`SetFeatures`/`SetStartInTray`/`GetLogs`/`DeleteDevice`/`SetDefaultDevice`/`StartPair`/`ConnectDevice`/`CancelPair`/`ConnectSavedDevice`/`DisconnectAllDevices`/`NotifyWindowReady`/`GetTransferState`/`StartPush`/`StartPull`/`CancelTransfer`/`GetDefaultDownloadDir`/`SavePushRemoteDir`/`SavePullLocalDir`/`ListPhoneDir`/`ListLocalDir`/`PickLocalFiles`/`PickLocalFolder`，其中 `NotifyWindowReady` 仅用于最大化恢复时通知隐藏窗口显示）；配对进度用事件 `pair:update`，文件拖入用 `transfer:files-dropped`（窗口开启 `EnableFileDrop`，`events.Common.WindowFilesDropped` 转发），前端从 `/wails/runtime.js` 引入 `Events` 与 `Window`（`Window` 仅用于无边框顶栏的窗口控制与最大化状态同步）。改暴露方法或 JSON 模型后必须运行 `wails3 generate bindings -b -d cmd/borrowmic-ui/web/bindings ./cmd/borrowmic-ui`。
- 文件互传 Tab 轮询仅在文件互传 Tab 可见且窗口前台有焦点时进行：每 1.5 秒刷新会话/功能状态，有进行中任务时每 250ms 拉取传输进度，切走/失焦/隐藏即停；手机目录弹窗复用 `.modal-backdrop` 层级（低于 toast）并把 `.app` 设为 `inert`，支持 `Esc`/遮罩关闭与 `Tab` 焦点循环，目录/路径文本只用 `textContent` 渲染；选择列表与传输进度不依赖主界面状态重绘键，需独立刷新。选择列表与手机目录弹窗必须使用固定高度虚拟滚动（push/pull 列表最大约 260px、行高 28px；手机目录行高 34px），直接多选/拖入的全部顶层项全部计入并展示、目录首次展开才按需读取单层并缓存，不能截断为固定条数或把 1000 项全部挂到 DOM；`UIService.ListLocalDir` 等接口变更时需重新生成 Wails bindings。
- 日志页懒加载：仅切到日志 Tab 时调用 `GetLogs(since)` 并每 1.5 秒增量轮询，切走/隐藏/关闭即停；后台日志从启动起持续写入环形缓冲，首次从 seq 0 全量补齐；日志文本不得用 `innerHTML`。日志页 `#logs-subtitle` 固定为“本标签页打开时每 1.5 秒增量刷新。”，后台失联/重启提示只放 `#logs-status` 或 toast，清空显示用 toast，不得覆盖该说明。
- 设置页顶栏 `#backend-badge` 正常时隐藏，仅后台失联（`backendAlive=false`）时显示“后台已断开”警示标签；连接页「手机连接」说明收在标题旁 `#connect-help-btn` 点击展开的 `#connect-help-popover`（不靠 hover；再次点击、点击外部、按 `Esc`、切换 Tab 或打开删除弹窗时收起），正文保留“所有功能全部关闭”与“‘断开所有’按钮”措辞。
- 删除已保存设备的确认必须使用应用内 `#delete-backdrop`/`#delete-dialog` 模态（不得使用 `window.confirm`/`alert` 等 WebView 原生弹窗）：首行型号与序列号、次行连接地址，缺字段时分别显示“型号未记录”“序列号未记录”“暂无连接地址”；默认焦点在「取消」，支持 `Esc`/点击遮罩取消、`Tab` 焦点循环、删除请求期间禁用按钮，成功后关闭并 toast，失败保留弹窗提示；弹窗期间 `.app` 设为 `inert`，层级在 toast 之下（`.toast` z-index 99 > 遮罩 98）。
- `settings.GetSavedState` 读取本地配置/存档/配对状态与后台会话快照，不执行 ADB/getprop 不阻塞；发现旧版 `LastWirelessAddress/LastSerial` 记录时先在内存迁移，并尝试经 `config.Update` 补写回 `PairedDevices`（仅首次，写回失败仍显示内存迁移结果）；无线首屏默认离线，仅按会话快照把当前活跃/连接中的无线标在线并标活跃。连接/删除通过日志桥入队，以后台会话快照为准；删除活跃/连接中/重连中的无线必须拒绝。`settings.GetState` 只在后台存活时调用 `adb.GetDevices` 复用 15037 server，后台未运行不得自行拉起 server；已保存无线在线只按后台会话快照，不逐个查询无线或对其 getprop；USB 仍实时查询，getprop 按序列号缓存且只读当前在线首次出现的 USB。连接页与文件互传页轮询仅在对应 Tab 可见且窗口前台有焦点（`!document.hidden && document.hasFocus()`）时进行；日志页轮询仅在日志 Tab 可见且页面未隐藏（`!document.hidden`）时进行，不要求窗口有焦点，切走/隐藏/关闭即停。
- 手动「连接」无线只查目标那一条已保存记录（或其 mDNS 候选），不得遍历 `PairedDevices`；保存地址优先，但 `connect` 限时 2 秒、`getprop` 限时 1.5 秒；旧地址返回 `already connected` 或 transport 半开/身份不匹配时在有界时间内清理并标记该地址本次不再重试，再继续 mDNS 新端口，不能饿死 mDNS。含硬件序列号的存档（ID 非 `IP:port`）必须与 `getprop` 序列号匹配；仅当 `getprop` 未返回序列号时回退比较 `dev.Serial == id`。只有旧式仅地址/地址型 ID 记录才允许按地址或型号兼容匹配（型号匹配要求 `IsIPPortSerial(id)` 且记录与当前型号均非空且相等）。USB 目标必须在当前在线 USB 中按序列号经 `getprop` 校验。手动断开/切换只在本次后台进程内抑制自动重连，不写配置；`disconnected` 状态下热更新功能开关也不得自动重连，直到手动点击某台设备的「连接」。

## 常见坑

- **COM 线程**：`internal/audio` 用固定 `runtime.LockOSThread` 的 MTA goroutine 调用 COM，接口指针用 `unsafe.Pointer` 并注意 `Release`，不跨 goroutine 传递裸 COM 指针。
- **按应用路由**：AudioPolicyConfig 接口 IID 随 Windows 版本变化（Win10/Win11 不同），Set/Get vtable 索引 25/26；目标进程尚无音频会话时返回 `E_INVALIDARG`，需轮询且每个新 scrcpy PID 都要重设，持久化偏好不会自动生效。细节以 `internal/audio/router.go` 为准。
- **`-Probe` 的 ffmpeg 参数**：dshow 输入必须写成 `-i audio=<设备名>`，不要在值里再包英文双引号；`FindFfmpegPath` 只从全局 PATH 查找 `ffmpeg`，不得写死绝对路径。
- **子进程输出**：用无固定行长度上限的 `lineWriter` 并设置 `cmd.WaitDelay=1s`，避免孙进程占管道拖住退出/重连；退出码从 `cmd.ProcessState` 读取。
- **命名互斥量与线程**：`config.Update` 与 `internal/session/lock.go` 的会话锁守卫互斥量必须在同一 OS 线程等待和释放（`runtime.LockOSThread`），否则 goroutine 迁移后 `ReleaseMutex` 失败会卡到 10 秒超时；会话锁的检查失效/删除/写入/释放必须置于会话级守卫内，避免 TOCTOU 误删新锁。
- **ADB 命令必须有界**：`adb.RunContext` 设 `WaitDelay=1s`；`GetDevices` 3 秒、mDNS 发现 3 秒（每轮最多 connect 4 个候选）、常规 `adb connect` 5 秒、启动/手动无线候选 `adb connect` 2 秒且 `getprop` 1.5 秒、`adb pair` 20 秒；`WaitDeviceReconnect` 重启 server 的 ctx 必须从调用方派生。`-Status`、设置页设备查询、剪贴板锁屏 `dumpsys`、探测 ffmpeg、scrcpy 版本检测等外部命令同样要有超时。
- **无线启动与手动连接**：启动自动连接先用实时 `getprop`（1.5 秒）确认已在线的无线设备健康且与存档身份匹配（跳过半开/陈旧 transport，无响应设备冷却 2 秒），健康则复用；否则 mDNS 优先（同 IP 优先，候选 connect 2 秒、验收等待 2 秒），没有可验收候选才用 `LastWirelessAddress` 每 5 秒兜底（跳过刚试过的 mDNS 候选地址）。手动连接先试保存地址，旧地址 `already connected`/半开候选在有界时间内 `DisconnectAll` 清理并标记不再重试，随后继续 mDNS，不能长期阻塞；`WaitDeviceReconnect` 是独立逻辑。
- **重连校验**：锁屏/解锁时部分厂商重启 adbd，端口和序列号形式可能变化；身份信息优先取 `getprop` 的 `ro.serialno`（缺失回退 `ro.boot.serialno`），断开前取得过硬件序列号时要求候选设备序列号一致，断开前未取得过时才允许按型号（再不行按连接序列号）兼容确认，并复检 SDK ≥30。`WaitDeviceReconnect` 只锁定断开前的设备，绝不遍历 `PairedDevices`；无线立即并每 2 秒执行 `adb mdns services`（优先同 IP、允许其他 IP，每轮最多 4 个候选），保存的旧 `IP:旧端口` 仅在 mDNS 5 秒后且本轮无可验收候选时每 8 秒兜底（connect 2 秒）；不前置探测旧 transport；所有候选（含旧地址 `already connected`）只在 connect 后对候选地址执行 1.5 秒实时 `getprop`（`SDK>0` 且身份匹配）验收，通过后才写回 `LastWirelessAddress` 并返回 `DeviceInfo`。连续 6 秒没有候选通过完整验收且剩余时间足够约 5 秒限时重启时，经应用层回调重启专用 15037 server 清空陈旧缓存，重启后清空本地候选节流并立即重新发现，但不延长 deadline、不重置旧地址节流；新 server 同步更新 `bin\adb-server.json` 并纳入同一退出清理 Job。USB 不参与重启/IP/mDNS，只查原序列号是否重现并按 1 秒节流 `getprop`。
- **桌面会话编排**：功能控制器以 desired/bound、`stateEpoch`、`deviceGen` 串行重启同一功能（旧代次清理完再启动），不同功能互不依赖；`SetDesired`/`UnbindAll` 不阻塞命令循环；`ready` 递增 `deviceGen` 并统一 `BindAll`，事件带代次并由 manager 丢弃旧代次；`DeviceLost` 先解绑全部再统一重连；`Fatal` 只停该功能。`UpdateFeatures` 不重启设备会话，不按功能组合枚举场景；主循环 `handleFeatures` 会先做热开启校验（缺少所需组件时拒绝该次更新，不影响当前功能），首次启用功能还会经 `ensureInfra` 初始化基础设施（最长约 20 秒），再设置期望开关并回复（`/api/features` 写超时 30 秒）。`runDeviceJob` 的 disconnect/手动切换/自然失败清理先 `WaitAllCleanup(5s)` 再 `adb disconnect`。重连中的 `serverGuard.restart` 只重启专用 15037 server 并重新纳管 PID，不绕过 marker/Job。`ConnectSavedWireless` 失败/超时需清理残留不匹配 transport；配对面板 `ConnectDevice(address)` 只负责连接并保存，要采音仍需在已保存行点击「连接」。
- **剪贴板锁屏与协议**：Android 10+ 只有前台焦点应用或默认输入法能读剪贴板，锁屏/息屏时 shell 身份的 scrcpy-server 无法读写，电脑→手机发送成功也可能无法粘贴；限定亮屏解锁可用，并通过 `dumpsys power`/`dumpsys window` 抑制锁屏误报日志。`internal/clipbridge` 按 scrcpy v5.1 控制协议编解码 `SET_CLIPBOARD`/`TYPE_CLIPBOARD`/`GET_CLIPBOARD`，文本上限约 256 KB 按 UTF-8 边界截断；`GET_CLIPBOARD` 仅用于 `clipboard_autosync=false` 的 live 辅助实例；退出/重连清理 reverse 与设备 jar；清理 adb 命令必须有界超时；`clipbridge/server.go` 的启动 `push`/`reverse` 使用 5 秒单步超时 `adb.RunContext` 并响应 ctx；`IsDeviceLost` 区分传输/连接错误与本地错误。
- **文件互传**：`internal/filetransfer.Manager` 严格单任务，`Start` 拒绝运行中任务；取消通过取消 context 结束 adb 子进程并用 `WaitDelay` 回收，不能把 `defer cancel()` 造成的正常返回误判为取消。Windows 版 adb 用源路径 basename 推导目标文件名会截断中文，目标只给目录（或路径加双引号）都不行，必须预建目录并逐文件传完整源/目标路径；pull 递归创建中文目录可能触发 `Illegal byte sequence`，本地目录必须由程序用 `os.MkdirAll` 自建再逐文件 pull 显式本地路径。pull 自动重命名扩展名取最后一个 `.`（`a.tar.gz` → `a.tar (1).gz`），无扩展名或点文件生成 `.env (1)`；目标占用用 `os.Lstat` 检查（文件/目录均算占用），并避开本批计划路径与已分配路径。push 进度按 adb 输出逐行/`\r` 解析并汇总本地总字节；`pull -a` 保留时间戳，本机 `adb push` 无 `-a` 参数，`--sync` 仅推送时间戳不同文件不可用于覆盖式互传；`-z` 压缩与 `-Z` 关闭压缩互斥，固定显式 `-Z`。后台任务状态只由后台进程保存，设置页仅轮询/转发；关闭开关、切换/断开会话、托盘退出都需取消并等待任务清理，避免遗留 `adb.exe` 子进程；部分完成失败必须汇总失败文件与已完成数量。**Windows 下载目录重定向**：`SHGetKnownFolderPath(FOLDERID_Downloads)` 必须用 `KF_FLAG_DONT_VERIFY`（或不带 flags），不能用 `KF_FLAG_DEFAULT_PATH`，否则会忽略用户自定义的下载位置返回出厂 `C:\Users\<用户>\Downloads`；目录记忆只保存用户在本页确认/更改过的值，避免轮询状态覆盖刚改的目录。
- **测试后清理**：真实音频、`-Probe`、强关测试后必须恢复测试前原默认音频，并确认无残留 `scrcpy.exe`、`BorrowMic.exe`、`BorrowMicUI.exe`、15037 `adb.exe fork-server`、`bin\audio-state.json`、`bin\session.lock`、`bin\ui-bridge.json`；真机剪贴板测试后确认无残留剪贴板实例、临时 `adb reverse` 和 `borrowmic-clip*.jar`；文件互传测试后确认无残留 `adb.exe push/pull` 子进程与临时目录，真机测试不得写入未验证结论；残留失效 `bin\adb-server.json` 属正常。

## 常用命令

在项目根目录执行：

```powershell
.\build.ps1                          # 构建 BorrowMic.exe 与 BorrowMicUI.exe
gofmt -l .
go vet ./...
go test -count=1 -timeout 400s ./...   # 单元与 Mock 端到端（internal/app 完整套件耗时可能超过 3 分钟）
wails3 generate bindings -b -d cmd/borrowmic-ui/web/bindings ./cmd/borrowmic-ui   # 仅修改设置页服务接口后需要
.\BorrowMic.exe --version
.\BorrowMic.exe -Status
.\BorrowMic.exe -Probe                # 需要 ffmpeg
.\BorrowMic.exe -RestoreAudio
.\BorrowMic.exe -Pair
.\scripts\package-release.ps1 -Version 1.0.1   # 生成 dist/ 发布资产（需要先构建）

# 可选真实环境测试（会临时修改默认音频/启动真实 ADB server）
$env:BORROWMIC_LIVE_AUDIO_TEST = '1'; go test ./internal/audio -run Live -v; Remove-Item Env:BORROWMIC_LIVE_AUDIO_TEST
$env:BORROWMIC_LIVE_ADB_TEST = '1';   go test ./internal/adb -run Live -v;   Remove-Item Env:BORROWMIC_LIVE_ADB_TEST
# 真机剪贴板端到端（需手机亮屏解锁并保持专用 15037 环境变量；指定 worktree 根目录与当前在线序列号）
$env:BORROWMIC_LIVE_CLIPBOARD_TEST = '1'; $env:BORROWMIC_LIVE_ROOT = '<worktree根目录>'; $env:BORROWMIC_LIVE_SERIAL = '<IP:端口>'; go test -count=1 ./internal/clipbridge -run TestLiveClipboardSync -v; Remove-Item Env:BORROWMIC_LIVE_CLIPBOARD_TEST,Env:BORROWMIC_LIVE_ROOT,Env:BORROWMIC_LIVE_SERIAL
# Windows 剪贴板读写 live 测试
$env:BORROWMIC_LIVE_CLIPBOARD_TEST = '1'; go test -count=1 ./internal/winclip -run TestClipboardRoundTripLive -v; Remove-Item Env:BORROWMIC_LIVE_CLIPBOARD_TEST

# 手动排查 ADB 时必须同时设置三个环境变量，结束后关闭临时 server
$env:ANDROID_ADB_SERVER_PORT = '15037'
$env:ADB_MDNS_AUTO_CONNECT = '0'
$env:ADB_BURST_MODE = '1'
.\scrcpy\adb.exe devices -l
.\scrcpy\adb.exe kill-server
```

不要运行 `.\scrcpy\adb.exe pair --help`（可能等待交互输入）。Mock 测试位于 `internal/app/testdata/mock`，通过 `MOCK_STATE_DIR` 下的 `devices.txt`、`mdns.txt`、`scrcpy-modes.txt` 等文件驱动。

## 验收记录（仅维护者本地）

`Docs/验收记录.md` 是本项目维护者的本地验收记录，不纳入 Git；公开仓库中不存在该文件属于正常情况。克隆公开仓库后不需要创建或提交这个文件。

如果本地存在 `Docs/验收记录.md`，每次完成新功能、缺陷修复或用户可见行为变更并按下方要求测试后，必须在文件末尾追加一条记录，至少包含：日期、改动摘要、测试环境、执行的自动测试命令及结果、真机/手动验证结果、尚未验证事项或备注。只记录实际执行过的测试，未验证内容必须明确标注。不要把验收记录的具体内容、单台测试机的设备名或测试数据写入 `README.md`、`AGENTS.md`、`Docs/使用说明.md` 等公开文档。

## 验证与 Git 约定

- 修改后至少通过 `gofmt -w .`、`go vet ./...`、`go test -count=1 ./...`、`.\build.ps1` 和 `.\BorrowMic.exe --version`。
- 改音频逻辑：运行真实音频 live 测试或 `-Probe`，确认默认播放未变、默认录音恢复、备份删除。
- 改 ADB server/Job/子进程清理：除 Mock 集成测试外再运行真实 ADB live 测试；能连真机时验证正常退出与强关后无残留进程。
- 改设备/状态逻辑：运行 `.\BorrowMic.exe -Status`，确认无误写、默认音频正常且退出后无临时 15037 server。
- 改剪贴板逻辑：至少运行 `internal/winclip` 与 `internal/clipbridge` 单元测试及主流程/`-Clipboard` 的 Mock 集成测试；能连真机时在亮屏解锁状态运行 `TestLiveClipboardSync`，并验证 ADB 重连后剪贴板实例随新序列号重启；锁屏/息屏只能验证不打印误导日志，不得声称支持锁屏同步。
- 改文件互传逻辑：至少运行 `internal/filetransfer`（fake adb 覆盖逐文件完整路径、中文目录/文件名、目录预建、push 覆盖、pull 自动重命名各种情形、进度/汇总、失败、取消与单任务拒绝）、`internal/settings`（含 `ListLocalDir` 与超过 2000 项 `parseLsOutput` 不截断、`SavePushRemoteDir`/`SavePullLocalDir` 持久化与 `GetDefaultDownloadDir` 对当前 Windows 已知文件夹的重定向）、`internal/config`、`internal/uibridge` 及 `cmd/borrowmic-ui` 测试（前端文案/Tab 顺序/禁用态静态检查；必要时用 mock 页面脚本验证虚拟滚动、目录展开、禁用态与目录记忆）；能连真机时验证中文目录/文件名 push/pull、本地同名 pull 自动重命名、取消、关闭设置窗口后继续与重开恢复、推送时间戳（`stat`）、1000 项目录/文件展示以及 `ADB_BURST_MODE=1`/关闭时的传输速度对比；无真机时不得声称真机互传、时间戳或 burst 性能已验证。
- 改桌面模式/设置页时验证：后台未运行时直接启动 `BorrowMicUI.exe` 应直接退出（退出码 1）；无参数启动 `BorrowMic.exe` 无控制台窗口且默认打开设置页；关闭设置窗口后 `BorrowMicUI.exe` 与 WebView2 子进程退出、`BorrowMic.exe` 与采音/剪贴板/进行中的文件传输继续运行；再次运行 `BorrowMic.exe` 通过单实例打开设置页；托盘“退出”（可用 `WM_COMMAND`/`cmdExit` 或真实菜单）后所有进程与 `bin\ui-bridge.json`、`bin\audio-state.json`、`bin\session.lock` 清理干净且默认录音恢复；强杀 `BorrowMic.exe` 后 scrcpy 与 Job 内 ADB server 结束、下次启动自动恢复音频备份。
- 只有真机实测后才能声称对应真机场景通过；测试结果按“验收记录（仅维护者本地）”更新。
- 仓库为独立 Git 仓库，主分支 `main`。按一个完整可验证的改动提交，信息用 `<type>(<scope>): <中文摘要>`；不提交 `BorrowMic.exe`、`BorrowMicUI.exe`、`bin/`、`config.json`、`dist/`、日志或临时文件；`scrcpy/` 是唯一随仓库跟踪的第三方二进制目录。并行副本用 worktree 并完整复制忽略资源，不用 Junction 共享 `scrcpy/` 或 `config.json`。
- 发布流程：更新 `internal/app/app.go` 的 `Version`（升级 scrcpy 时同步 `scripts/scrcpy.lock.json` 并替换 `scrcpy/`），提交后推送 `v*` 标签；GitHub Actions 在 `windows-latest` 运行测试并用 `scripts/package-release.ps1` 生成上传 Release 资产。