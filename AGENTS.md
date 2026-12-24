# AGENTS.md

本文件供在此仓库工作的 AI 编程代理阅读。项目介绍见 `README.md`，完整使用说明见 `Docs/使用说明.md`。保持本文件简短，只记录会影响实现决策的项目地图、约束和验证方法；不写过程性状态、单台测试机细节或完整函数清单。

## 项目定位

BorrowMic（借麦）是把 Android 11+ 手机当作 Windows 电脑麦克风的本地工具：

- 手机端不安装 App、不使用浏览器或扫码页面；通过 `scrcpy\` 中的 scrcpy 便携版（含 `adb.exe`、`scrcpy-server`）临时启动服务端，以 shell 身份调用 Android `AudioRecord` 采集音频。
- 电脑端是纯 Go 双可执行文件（Windows x64，`CGO_ENABLED=0`），无常驻辅助进程、无看门狗：`BorrowMic.exe` 为无窗口桌面后台（采音/剪贴板运行与纯 Go 系统托盘合一，不 import Wails；`-H windowsgui` 构建），`BorrowMicUI.exe` 为按需启动的 Wails v3 多 Tab 图形设置页（WebView2），关闭窗口即进程退出并释放 WebView2。
- 默认运行 `BorrowMic.exe`（无显式 CLI 参数）进入桌面模式：单实例互斥 `Local\BorrowMicTray`（已有实例则打开设置页并退出），默认拉起设置页，`config.StartInTray=true` 或 `-Tray` 时只驻留托盘；关闭设置页后后台继续运行。正常退出唯一方式是托盘右键“退出”：先 `WM_CLOSE` 设置窗口，再取消后台会话（恢复默认录音、结束 scrcpy/剪贴板）、关闭 ADB server/Job、释放会话锁并删除日志桥文件；正常退出不调用 `adb disconnect`，由专用 ADB server 关闭自然断开无线连接。显式 CLI 参数（`-Status`/`-Pair`/`-Clipboard`/`-Mode` 等）保留原控制台命令行行为，不拉起设置页。
- 桌面后台采用“统一设备会话层 + 功能控制器”编排：`desktopSessionManager` 只处理命令循环、快照与期望开关；`device_session.go` 只负责设备连接、落档、SDK 校验、`WaitDeviceReconnect` 与手动断开清理，不引用具体功能；`feature_runtime.go` 为每个 `featureID`（`mic`/`clipboard`）维护期望/绑定状态与设备代次，同一功能新代次等旧代次清理完再启动，不同功能互不等待；`feature_mic.go`/`feature_clipboard.go` 是独立 worker。设备 `ready` 后统一绑定并递增设备代次，旧代次事件丢弃。任何一个功能报告 `DeviceLost` 只触发一次统一重连（立即解绑全部功能）；单功能 `Fatal` 只标记该功能不可用、不连带停掉其他健康功能，只有没有任何可运行功能时会话才回到 `idle`。热开启麦克风时缺少 scrcpy/虚拟声卡、热开启剪贴板时缺少 scrcpy-server 或本次启动带 `-NoClipboard` 只拒绝该次热更新，不改变当前运行功能。会话状态为 `idle`/`connecting`/`running`/`reconnecting`/`disconnected`，经日志桥 `GET /api/session`、`POST /api/connect`、`POST /api/disconnect`、`POST /api/features` 暴露；`POST /api/features` 同步等待主循环确认，其余控制请求只入队不阻塞 HTTP。用户手动「断开所有」或切换目标时先有界等待功能清理（最多 5 秒）再执行无参数 `adb disconnect` + 停止旧 scrcpy/剪贴板 + 恢复默认录音，本次运行抑制自动重连（仅内存有效，不持久化，重启软件恢复自动连接）；USB 不受 `adb disconnect` 影响，USB 会话停止后仍在 ADB 列表显示但不再采音。会话自然失败且已有目标、或手动切换/断开清理时调用 `adb disconnect`；正常托盘退出不调用。`-Clipboard` 纯命令行分支保持原样，不参与桌面编排。
- 设置页多 Tab：「连接」以 `config.PairedDevices` 中的已保存无线手机为主体（显示在线/离线；无线在线只以后台会话快照为准，打开时先通过 `GetSavedState` 只读本地配置立即渲染，当前后台会话正在使用的那台标为在线/使用中，其余已保存无线默认离线，不等待 ADB），再异步通过 `GetState` 刷新 USB 在线设备并追加到列表（USB 仍实时通过 ADB 查询、缓存 getprop 结果；仅展示、不落盘、不提供删除，拔出即消失）；在线但未存档的无线设备不得混入列表。旧版只有 `LastWirelessAddress/LastSerial` 的记录由 `adb.EnsureLegacyWirelessSaved` 在后台启动或首次读取时补入存档；任何无线连接成功（自动/手动/配对/重连）必须先通过 `saveConnectedDevice`/`adb.RecordWirelessConnection` 落档，再执行 SDK/虚拟声卡检查，USB 不保存。连接页顶部有当前会话状态条与全局「断开所有」按钮；已保存无线行提供「连接」「设为默认（非默认时）」「删除」，USB 行只提供「连接」；不提供行内断开按钮。点击「连接」是一键切换：后台停止当前会话、无参数 `adb disconnect`、再只连接该目标（无线只查这一条存档记录并在身份校验失败时清理不匹配候选，USB 仅按当前在线设备校验序列号）；当前活跃/连接中/重连中的设备禁止重复连接和删除。连接页仅在连接 Tab 可见且窗口处于前台（`document.hasFocus()` 且未隐藏）时每 1.5 秒静默刷新，切走、失焦、最小化或隐藏即停，并缓存 getprop 结果、跳过未变化的 DOM 重绘；「功能」含 `MicEnabled` 默认 `true`、`ClipboardSync` 默认 `true`、`StartInTray` 默认 `false`，文件互传仅置灰占位“即将推出”且不写配置；功能页使用本地草稿 + 「保存」按钮统一调用 `SaveFeatures` 落盘并热应用（启动方式仅下次启动生效），勾选本身不写配置、刷新状态不得覆盖未保存草稿；「日志」后台从启动起持续写入内存环形缓冲，仅在切换到该 Tab 时全量补齐并每 1.5 秒增量拉取，切走或隐藏即停。两项功能都关闭启动时后台仍驻留托盘，不抢占会话锁/不启动专用 ADB server，直到首次保存开启至少一项后才延迟初始化并自动连接；运行中热关闭全部功能会停止会话并恢复默认录音，但不执行用户式 `adb disconnect`。
- 后台日志经 `internal/uibridge` 提供：内存环形缓冲（最近 2000 行）+ 仅监听 `127.0.0.1` 随机端口和随机 token 的 HTTP（`/api/ping`、`/api/logs?since=`），发现文件 `bin\ui-bridge.json` 带随机 `instance` 标识，后台重启后变化，前端据此重置增量游标并重新全量拉取；`console.NewLogOnly` 不写控制台/标准输出，仅转发日志行。
- 支持 USB 有线 ADB 和局域网无线 ADB；复用本机已有的虚拟声卡（优先 `Steam Streaming Microphone`，其次 `VB-CABLE`），不安装驱动；两者都不存在时提示用户自行安装 VB-CABLE。
- 运行时只临时切换默认录音（Capture），不修改系统默认播放（Render）；把 `scrcpy.exe` 的输出按应用路由到虚拟输出端，退出时恢复原默认录音。
- 可选附带手机 ↔ 电脑纯文本剪贴板同步：默认随借麦自动启动，可用 `-Clipboard` 单独运行、`-NoClipboard` 或 `config.json` 的 `ClipboardSync=false` 关闭；仅在手机亮屏并解锁时双向可用，锁屏/息屏时两个方向均不支持。
- 启动入口：直接运行 `BorrowMic.exe`；`启动无线ADB配对.cmd`、`恢复默认音频设备.cmd` 分别对应 `-Pair`、`-RestoreAudio`，脚本通过 `%~dp0` 定位同目录的 `BorrowMic.exe`。出错暂停 `-PauseOnError` 默认开启，显式 `-PauseOnError=false` 关闭（包括参数解析错误路径）。

## 技术栈与目录

Go 1.27.5，模块名 `borrowmic`，仅依赖 `golang.org/x/sys`。Windows 集成使用 Go 系统调用、COM 和 WinRT；子进程清理使用 Windows Job Object。

| 路径                     | 职责                                                                                                                                                                                                                      |
| ---------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `cmd/borrowmic/`       | 程序入口、版本输出、解析参数和出错暂停                                                                                                                                                                                                     |
| `internal/cli/`        | 参数定义、校验与 Usage                                                                                                                                                                                                          |
| `internal/config/`     | `config.json` 读写、兼容旧字段、原子保存与损坏备份                                                                                                                                                                                        |
| `internal/console/`    | 控制台 Unicode 输出（`WriteConsoleW`）                                                                                                                                                                                         |
| `internal/win/`        | 进程/端口查询、COM 辅助、Job Object、挂起创建子进程与逐行输出                                                                                                                                                                                  |
| `internal/audio/`      | 音频端点发现、默认录音备份/切换/恢复、按应用输出路由、ffmpeg 回环探测                                                                                                                                                                                 |
| `internal/winclip/`    | Windows 剪贴板纯文本读写与序列号轮询                                                                                                                                                                                                  |
| `internal/clipbridge/` | 独立剪贴板 scrcpy-server 控制通道、剪贴板协议编解码与双向同步循环                                                                                                                                                                                |
| `internal/adb/`        | 专用 ADB server 生命周期、设备发现、mDNS、配对与重连身份校验                                                                                                                                                                                  |
| `internal/scrcpy/`     | scrcpy 参数、启动、警告过滤、按应用路由轮询与退出码传递                                                                                                                                                                                         |
| `internal/session/`    | `bin\session.lock` 原子抢锁、失效锁清理与会话识别                                                                                                                                                                                      |
| `internal/settings/`   | 设置页后端服务（配置合并更新、已保存手机与在线状态、会话快照/活跃标记/控制转发、异步配对/连接任务、日志桥读取、退出清理临时 ADB server），不依赖 Wails                                                                                                                                   |
| `internal/uibridge/`   | 后台日志环形缓冲、本机回环 HTTP 桥（日志/会话控制端点与实例标识）与发现文件读写，供设置页读取内存日志和控制单活动会话                                                                                                                                                          |
| `internal/tray/`       | 纯 Go Windows 托盘（隐藏窗口 + `Shell_NotifyIconW`）、单实例互斥量 `Local\BorrowMicTray`、按需拉起并优雅关闭设置窗口                                                                                                                                  |
| `internal/brandicon/`  | 内嵌图标资源（`icon.png`/`tray.png`/`icon.ico`）                                                                                                                                                                                |
| `cmd/borrowmic-ui/`    | Wails v3 设置页入口、`UIService` 包装与嵌入的 `web/` 静态资源及生成的 `web/bindings/`                                                                                                                                                       |
| `internal/app/`        | 无窗口桌面模式（托盘+后台合一）、`desktopSessionManager` 命令编排、`device_session.go` 统一设备会话层与 `feature_runtime.go`/`feature_mic.go`/`feature_clipboard.go` 功能控制器、`-Clipboard`/`-Pair`/`-Tray`/`-Status`/`-RestoreAudio`/`-Probe` 分支、状态页与清理 |
| `scripts/`             | 发布打包脚本与 scrcpy 官方包版本/校验清单                                                                                                                                                                                               |

`scrcpy/` 是随仓库固定提供的上游 Windows x64 便携包，保持上游文件原样，升级时整体替换并同步 `scripts/scrcpy.lock.json`。运行/构建产物不纳入 Git：`BorrowMic.exe`、`BorrowMicUI.exe`、`bin/`、`config.json`、`dist/`。`build.ps1` 构建根目录 `BorrowMic.exe`（`-H windowsgui`）与 `BorrowMicUI.exe`（`-tags production -H windowsgui`）并恢复当前终端的 Go 环境变量；显式 CLI 模式通过 `console.EnsureConsole` 附加父控制台并补齐标准句柄（标准输出为管道/文件时不替换）。`scripts/package-release.ps1` 负责本地与 CI 共用的发布打包，便携包与发布资产需同时包含两个 exe。`cmd/borrowmic-ui/web/` 为无构建步骤的静态页面（HTML/CSS/ES module），JS 绑定由 Wails v3 CLI 生成并提交。

## 核心流程

1. 抢 `bin\session.lock`，清理本项目残留的 scrcpy/adb shell；如有残留 `bin\audio-state.json` 先恢复默认录音。
2. 初始化本工具专用的 15037 ADB server（关闭 mDNS 自动连接），校验/更新 `bin\adb-server.json`，并纳入独立 Job Object。
3. 解析设备：Auto 优先 USB；USB 不参与无线健康探测。无线启动自动连接先用实时 `getprop`（1.5 秒超时）确认 ADB 列表中已有无线设备的健康与存档身份（跳过半开/陈旧 transport，已知无响应设备 2 秒冷却），已有健康在线设备时直接复用；否则以 mDNS 为主路径（同 IP 优先，单轮最多 4 个候选，候选 connect 限时 2 秒并等待 2 秒验收），mDNS 没有可验收候选时才用 `LastWirelessAddress` 每 5 秒低频兜底（刚作为 mDNS 候选尝试过的地址跳过），读取 `getprop` 并要求 Android SDK ≥30。
4. 查找虚拟声卡，备份默认录音、切换 Capture 角色 0/1/2 并轮询回读校验。
5. 以挂起方式启动 `scrcpy.exe`，纳入独立 Job Object 后恢复运行；按应用把输出路由到虚拟声卡；处理设备断线后的自动重连。
6. 剪贴板同步复用同一 `scrcpy\scrcpy-server` 另起仅控制通道实例（独立设备 jar `/data/local/tmp/borrowmic-clipboard.jar`、独立 `adb reverse` 与独立 Job Object）：桌面模式由剪贴板功能控制器按需启停，CLI 模式仍使用 `clipboardRunner`/`-Clipboard`；scrcpy 断线重连后按新设备代次重启。剪贴板本地错误只影响自身，传输/控制连接/服务端意外退出归为 `DeviceLost` 参与统一重连。
7. 桌面模式下以上流程由 `desktopSessionManager` 通过设备会话层与功能控制器执行，设备层与功能层解耦；手动断开/切换会先有界等待功能清理再 `adb disconnect`。CLI 模式仍直接运行 `runMain`/`runClipboardOnly`。退出时恢复默认录音并校验，关闭 ADB server Job，释放会话锁。强关时由 Windows 内核关闭 Job 句柄完成清理。
8. 常规启动分支（`-Pair`/`-Probe`/`-RestoreAudio`/`-Status`/`-Tray` 之外）在检查 Probe 后调用 `ensureTray`：仅当 `BorrowMicUI.exe` 存在、未设 `BORROWMIC_NO_TRAY=1` 且托盘互斥量未占用时，以 `BorrowMic.exe -Tray` 隐藏启动托盘；Mock 测试根目录没有 UI exe，不会触发。

配置写入统一走 `config.Update`（命名互斥量 `Local\BorrowMicConfig` + 原子保存），主程序合并 `LastSerial`/`LastMode`/`LastWirelessAddress` 并在无线连接/重连成功时把设备写入 `PairedDevices` 存档（连接成功后先落档，USB 不保存），设置页只改功能开关或 `PairedDevices`/默认地址，CLI `-Pair` 同样只合并配对结果，避免整份覆盖丢字段；旧版只有 `LastWirelessAddress/LastSerial` 的无线记录会通过 `adb.EnsureLegacyWirelessSaved` 迁移为地址型 `PairedDevices` 记录。

`-Tray` 进入桌面模式且强制不自动显示设置页，与 `-Pair`/`-Probe`/`-RestoreAudio`/`-Status`/`-Clipboard`/`-NoClipboard` 等模式参数互斥。桌面模式下 `runDesktop` 先抢单实例互斥、加载配置与旧无线存档迁移、构造 `desktopSessionManager`，再用 `uibridge.StartWithControl` 启动日志桥（携带控制接口），随后 goroutine 运行会话主循环，主线程运行托盘消息循环；`tray.Run(uiExe, cleanup)` 退出时先关闭设置窗口再执行 `cleanup`（取消会话 → 等待会话清理恢复音频、关闭 Job 与释放会话锁 → 删除日志桥发现文件）。不再在桌面模式直接调用 `runMain`/`runClipboardOnly`。`runWithConsole` 不再自动拉起 `-Tray`，`BORROWMIC_NO_TRAY` 不再参与桌面模式判断。`-Status` 必须保持只读并输出 `ClipboardSync`、`MicEnabled` 与 `PairedDevices` 数量；`-Probe` 会临时切换默认播放并恢复；`-RestoreAudio` 会清理失效锁并恢复音频。

## 必须保持的约束

- 不得引入需要手机安装 App、浏览器或扫码页面的方案。
- 只使用 `scrcpy\` 内的 `scrcpy.exe` 和 `adb.exe`，不依赖系统全局 adb；不安装驱动、全局命令或修改系统音频端点列表。
- `scrcpy\` 随仓库固定提供，保持上游官方包原样（含 `LICENSE.txt`）；升级时整体替换目录，并同步 `scripts/scrcpy.lock.json` 的版本、文件名、URL 与 SHA-256。
- 启动脚本只使用 CMD + `%~dp0` 相对路径，不引入依赖绝对路径的 `.lnk` 快捷方式。
- 虚拟声卡支持范围只保留 `Steam Streaming Microphone`（优先）和 `VB-CABLE`（次选），不要重新引入网易等第三方虚拟声卡；两者都不存在时，启动、`-Status`、`-Probe` 都要提示用户自行安装 VB-CABLE。
- 专用 ADB server 使用 `ANDROID_ADB_SERVER_PORT=15037` 和 `ADB_MDNS_AUTO_CONNECT=0`；只操作 15037 server，绝不触碰 5037 端口上的其他 server。
- 不要重新引入看门狗或 `targetSerial`；只允许在用户主动点击「断开所有」/切换连接/会话自然失败清理时，在专用 15037 server 调用无参数 `adb disconnect`。正常退出和取消等待不调用 `adb disconnect`，由专用 ADB server 关闭自然断开无线连接。`adb disconnect` 不会移除 USB 设备，USB 防双采由单活动会话停止旧 scrcpy/剪贴板保证。
- scrcpy 和 ADB server 必须各用一个独立的 `KILL_ON_JOB_CLOSE` Job Object，不能共用；scrcpy 必须挂起创建、纳入 Job 后再恢复主线程。纳管失败时继续运行但明确告警。
- 音频切换只改默认录音（Capture 0/1/2），系统默认播放始终不改；`bin\audio-state.json` 必须原子写入，恢复失败时保留备份，不能丢失恢复依据。`SwitchAudioToVirtual` 只要已写入备份，后续任一步失败都必须自动回滚；回滚也失败时保留备份并在错误中说明，由调用方/退出清理再次尝试恢复。
- `bin\adb-server.json` 和 `config.json` 同样原子写入；`config.Load` 负责损坏备份，`-Status` 必须使用只读加载，不能生成 `.corrupt-*` 或修改文件。
- `-Pair` 不重启/关闭 ADB server；配对地址输入使用空格分隔 IP 与端口，自动补全本机内网 IPv4 前缀；配对后只自动连接与配对地址同一 IP 的 mDNS 候选。
- `-Status` 不抢锁、不改音频、不写文件；原本没有 15037 server 且无活动会话时，需清理查询临时拉起的 server；配置损坏、缺少 scrcpy/adb 或找不到虚拟声卡时退出码为 1。
- 剪贴板同步复用 `scrcpy\scrcpy-server` 但不得复用主采音实例：控制通道 socket 与 `scrcpy.exe` 一对一；剪贴板实例必须仅控制通道（`video=false audio=false control=true clipboard_autosync=true`）、独立设备 jar、独立 `adb reverse` 与独立 Job Object，退出时清理临时 reverse 和设备 jar。
- 剪贴板同步仅在手机亮屏并解锁时双向可用；不得引入需要手机 App/输入法/无障碍、root 或保持常亮的锁屏方案，不得把锁屏描述为可用；锁屏/息屏时不要打印误导性的“电脑 → 手机”成功日志（状态检测失败或字段缺失时默认保留日志）。
- `config.json` 的 `ClipboardSync` 默认 `true`；`-NoClipboard` 与 `ClipboardSync=false` 只关闭本次剪贴板同步，`-Clipboard` 与主会话共用会话锁，不能同时运行。
- 不把单台测试机的具体设备名、探测数值或日期结论写进 `README.md`、`AGENTS.md` 等公开文档；未真机验证的能力不得写成已验证。
- 托盘保持纯 Go，不得 import Wails/WebView2；`BorrowMic.exe` 与 `BorrowMicUI.exe` 均为 GUI 子系统构建，无参数桌面模式不得创建控制台窗口；`BorrowMicUI.exe` 拉起时不得设置 `HideWindow`/`CREATE_NO_WINDOW`（其 `SW_HIDE` 会让 Wails 窗口以隐藏状态启动）。托盘退出时先向设置窗口发送 `WM_CLOSE` 让其正常清理，超时再强制结束。
- 关闭设置窗口不是退出后台；不得把关闭窗口实现为退出进程。后台唯一正常退出入口是托盘右键“退出”；强杀时依赖 Job Object 结束 scrcpy/ADB server，遗留的 `bin\audio-state.json` 由下次启动的桌面会话执行器或 `runMain` 恢复默认录音。
- Wails v3.1 在 Windows 关闭最后一个窗口时直接 `PostQuitMessage`，不会触发 `OnShutdown`；`cmd/borrowmic-ui/main.go` 必须在 `wailsApp.Run()` 返回后显式调用幂等的 `svc.Shutdown()`，确保临时拉起的 15037 ADB server 被结束。
- 设置页前端只通过 `cmd/borrowmic-ui/service.go` 的 `UIService` 暴露方法（`GetSavedState`/`GetState`/`SaveFeatures`/`SetFeatures`/`SetStartInTray`/`GetLogs`/`DeleteDevice`/`SetDefaultDevice`/`StartPair`/`ConnectDevice`/`CancelPair`/`ConnectSavedDevice`/`DisconnectAllDevices`）；配对进度用事件 `pair:update`，前端从 `/wails/runtime.js` 引入 `Events`。修改暴露方法或 JSON 模型后必须用 `wails3 generate bindings -b -d cmd/borrowmic-ui/web/bindings ./cmd/borrowmic-ui` 重新生成绑定。文件互传占位不写配置，不得假装已实现。
- 日志标签页必须懒加载显示：只有切换到「日志」Tab 才调用 `GetLogs(since)` 并每 1.5 秒增量轮询，切走、隐藏或关闭窗口即停止；但后台日志采集不受 Tab 影响，从后台启动起持续写入内存环形缓冲，首次打开从 seq 0 全量补齐；日志显示不得使用 `innerHTML` 拼接后台文本（用 `textContent`）。
- `settings.GetSavedState` 只读取本地配置/存档、配对状态和本机回环的后台会话快照，不得执行 ADB、`getprop` 或阻塞首屏；已保存无线首屏默认离线，仅按会话快照把当前活跃/连接中的无线标为在线并标记活跃设备。「连接」与删除操作通过日志桥控制端点入队，必须以后台进程内会话快照为准；删除当前活跃/连接中/重连中的无线设备必须拒绝。`settings.GetState` 只在后台存活（日志桥可 ping 通）时调用 `adb.GetDevices` 复用后台管理的 15037 server，后台未运行时不得为刷设备列表自行拉起 ADB server；已保存无线是否在线只按后台会话快照标记（不逐个查询无线在线状态、不对无线执行 getprop），USB 设备仍实时查询并展示，getprop 结果按序列号缓存、只对当前在线且首次出现的 USB 设备读取。设置页轮询连接页（1.5 秒，仅在连接 Tab 可见且窗口处于前台拥有焦点时；blur/visibility 停止并在每次 tick 复核）和日志（1.5 秒）仅在前台对应 Tab 可见时进行，连接页整页 render 通过状态/设备 JSON 比较，无变化时跳过 DOM 重绘（设备列表另有独立 JSON 键跳过重建）。
- 手动「连接」无线设备只允许查目标那一条已保存记录（或其 mDNS 候选），不得遍历全部 `PairedDevices`；保留保存地址优先，但 `connect` 限时 2 秒、`getprop` 限时 1.5 秒，旧地址返回 `already connected` 或对应 transport 半开/身份不匹配时须在有界时间内清理并标记该保存地址本次不再重试，随后继续尝试 mDNS 新端口，不能长期阻塞 mDNS；带硬件序列号的已保存记录必须通过 `getprop` 硬件序列号匹配，只有旧式仅地址/地址型 ID 记录才允许地址或型号兼容匹配。USB 目标必须在当前在线 USB 中按序列号经 `getprop` 校验身份。手动「断开所有」与切换目标只在本次后台进程内抑制自动重连，不写配置、不持久化，下次启动仍按默认/启动规则自动连接；手动断开后的 `disconnected` 状态下热更新功能开关也不得自动重连，直到用户手动点击某台设备的「连接」。
- 真实运行验证需确认：无参数启动不出现控制台窗口且默认打开设置页；关闭设置窗口后 `BorrowMicUI.exe` 与 WebView2 子进程退出、`BorrowMic.exe` 与采音/剪贴板继续运行；再次运行 `BorrowMic.exe` 通过单实例打开设置页；托盘“退出”（可用 `WM_COMMAND`/`cmdExit` 或真实菜单）后所有进程与 `bin\ui-bridge.json`、`bin\audio-state.json`、`bin\session.lock` 清理干净且默认录音恢复；强杀 `BorrowMic.exe` 后 scrcpy 与 Job 内 ADB server 结束、下次启动自动恢复音频备份。
- `README.md` 不引用 `AGENTS.md`。更新用户可见行为时同步更新 `README.md` 和 `Docs/使用说明.md`。

## 常见坑

- **COM 线程**：`internal/audio` 使用固定 `runtime.LockOSThread` 的 MTA goroutine 调用 COM，接口指针用 `unsafe.Pointer` 并注意 `Release`，不要跨 goroutine 传递裸 COM 指针。
- **按应用路由**：AudioPolicyConfig 接口 IID 随 Windows 版本变化（Windows 10 与 Windows 11 不同），Set/Get 的 vtable 索引是 25/26；目标进程尚无音频会话时返回 `E_INVALIDARG`，需轮询，且每个新 scrcpy PID 都要重新设置，持久化偏好不会自动生效。细节以 `internal/audio/router.go` 为准。
- **`-Probe` 的 ffmpeg 参数**：dshow 输入必须写成 `-i audio=<设备名>`，不要在值里再包一层英文双引号；`FindFfmpegPath` 只从全局 PATH 查找 `ffmpeg`，不得写死机器相关的绝对路径。
- **子进程输出**：使用无固定行长度上限的 `lineWriter`，并设置 `cmd.WaitDelay=1s`，避免孙进程占用管道时拖住退出或重连；退出码从 `cmd.ProcessState` 读取。
- **Windows 命名互斥量与线程**：`config.Update` 与 `internal/session/lock.go` 的会话锁守卫互斥量必须在同一 OS 线程等待和释放（`runtime.LockOSThread`）；不得移除线程锁定，否则 goroutine 迁移后 `ReleaseMutex` 可能失败，其他进程/调用会卡到 10 秒超时。会话锁的“检查失效锁/删除/写入新锁/释放”必须置于会话级守卫互斥量内，避免 TOCTOU 误删新锁。
- **ADB 命令必须有界**：`adb.RunContext` 设置 `WaitDelay=1s`；`GetDevices`/`GetDevicesContext` 3 秒、mDNS 发现 3 秒（mDNS 候选每轮最多 connect 4 个）、常规 `adb connect` 5 秒、启动自动连接与手动已保存无线候选 `adb connect` 2 秒且 `getprop` 验收 1.5 秒、`adb pair` 20 秒；`WaitDeviceReconnect` 重启 server 的 ctx 必须从调用方派生，不能用 `context.Background()` 绕过取消。`-Status`、设置页设备查询、剪贴板锁屏状态 `dumpsys`、探测 ffmpeg、scrcpy 版本检测等外部命令同样要有超时，避免半开 transport 或异常子进程拖住轮询与退出清理。
- **启动与手动无线连接**：启动自动连接的已有在线无线设备必须经 `getprop` 健康与存档身份校验，已知无响应设备进入 2 秒冷却；无健康在线设备时 mDNS 优先（候选 connect 限时 2 秒、等待验收 2 秒），mDNS 没有可验收候选才由 `LastWirelessAddress` 每 5 秒低频兜底，若该地址刚作为 mDNS 候选尝试过则跳过。手动 `ConnectSavedWireless` 仍先试保存地址，但旧地址 `already connected`/半开候选在有界时间内 `DisconnectAll` 清理并标记不再重试，随后继续 mDNS，不能饿死 mDNS 候选；`WaitDeviceReconnect` 保持原有独立逻辑。
- **重连校验**：锁屏/解锁时部分厂商会重启 adbd，无线端口和序列号形式可能变化；重连必须使用 `getprop` 的 `ro.serialno`（缺失回退 `ro.boot.serialno`，再不行才比较型号）确认是同一台手机，并复检 SDK ≥30。`WaitDeviceReconnect` 只锁定断开前的当前设备，绝不遍历 `PairedDevices`；无线重连以 mDNS 为主路径（进入重连立即发现，之后每 2 秒执行 `adb mdns services`，候选优先同 IP、允许其他 IP，每轮最多 connect 4 个候选），保存的旧 `IP:旧端口` 仅在 mDNS 工作 5 秒后且本轮没有可验收候选时低频兜底（每 8 秒一次、connect 限时 2 秒）；无线不再前置探测 ADB 列表里的旧 transport，所有 mDNS/兜底候选 connect 后只对候选地址执行带 1.5 秒超时的实时 `getprop`（`SDK>0` 且身份匹配）验收，通过后才写回 `cfg.LastWirelessAddress` 并返回已校验的 `DeviceInfo`；连续 6 秒没有候选通过上述完整验收且剩余时间足够完成一次约 5 秒的限时重启时，通过应用层回调重启专用 15037 ADB Server 以清空陈旧 mDNS 缓存和旧 transport，重启后清空本地候选节流并立即重新发现，但不延长总 deadline、不重置旧地址兜底节流；重启后的新 server 必须同步更新 `bin\adb-server.json` 并重新纳入同一独立退出清理 Job；USB 不参与该重启，也不参与 IP/mDNS，只检查 ADB 列表里原序列号是否重新出现并按 1 秒节流执行 `getprop` 校验。
- **桌面会话编排**：`feature_runtime.go` 为每个功能维护 desired/bound、`stateEpoch` 与 `deviceGen`，同一功能重启用后台 supervisor 串行保证旧代次清理完再启动，`SetDesired`/`UnbindAll` 不阻塞命令循环；不同功能互不等待。设备 `ready` 事件递增 `deviceGen` 后统一 `BindAll`，功能事件带 `DeviceGen` 并由 manager 丢弃旧代次事件。`DeviceLost` 时先 `UnbindAll` 再通知设备会话进入统一重连；`Fatal` 只阻止该功能自重启，仅当没有任何可运行功能时才取消设备 job 回 idle。`UpdateFeatures` 只更新协议映射后的期望开关并立即回复，不直接重启设备会话，也不按“麦克风/剪贴板组合”枚举场景。`runDeviceJob` 的 `disconnect`/手动切换/自然失败清理会先 `WaitAllCleanup(5s)` 再 `adb disconnect`。无线重连等待中的 `serverGuard.restart` 只重启专用 15037 ADB Server 并重新纳管新 PID，不得绕过 marker/Job；此时功能已解绑，不应影响其他 ADB server。`ConnectSavedWireless` 失败/超时需清理残留的不匹配无线 transport；手动「连接」只处理目标一条记录，`ResolveUSBTarget` 只按当前在线 USB 校验序列号。配对面板的 `ConnectDevice(address)` 仍只负责配对后连接并保存，要开始采音需在已保存行点击「连接」。
- **剪贴板锁屏限制**：Android 10+ 只有拥有前台焦点的应用或默认输入法能读剪贴板，锁屏/息屏时 shell 身份的 scrcpy-server 无法读取；电脑 → 手机即使发送成功也可能在锁屏下无法粘贴。因此功能限定为亮屏解锁可用，并通过 `dumpsys power`/`dumpsys window` 的状态字段抑制锁屏时的误报日志。
- **剪贴板协议与清理**：`internal/clipbridge` 按 scrcpy v5.1 控制协议编解码 `SET_CLIPBOARD`/`TYPE_CLIPBOARD`/`GET_CLIPBOARD`，文本上限约 256 KB 并按 UTF-8 边界截断；`GET_CLIPBOARD` 仅用于 `clipboard_autosync=false` 的 live 测试辅助实例；退出/重连时清理临时 reverse 与设备 jar，不能影响主采音实例。清理用的 adb 命令必须有界超时，避免锁屏/重启 adbd 时旧 transport 半开把功能控制器清理和后续重连一起卡住；`clipbridge/server.go` 的启动阶段 `push`/`reverse` 使用带 5 秒单步超时的 `adb.RunContext` 并响应 ctx 取消，`clipbridge/errors.go` 用 `IsDeviceLost` 区分传输/连接类错误与本地参数/文件/协议错误。
- **重连误判 already connected**：锁屏 adbd 重启后旧无线 transport 可能短暂/半开地留在 ADB 列表中；旧保存地址执行 `adb connect` 可能返回 `already connected to ...`。`WaitDeviceReconnect` 不得把这种输出当作恢复成功，也不得跳过 mDNS 周期；保存地址兜底产生的 `already connected` 只进入统一 `getprop` 候选验收，无法响应或身份不符就立即放弃，mDNS 每 2 秒仍独立发现新端口。恢复与否只由实时 `getprop` 健康与身份校验决定。
- **测试后清理**：真实音频、`-Probe`、强关测试后必须恢复测试前原默认音频，并确认无残留 `scrcpy.exe`、`BorrowMic.exe`、`BorrowMicUI.exe`、15037 `adb.exe fork-server`、`bin\audio-state.json`、`bin\session.lock`、`bin\ui-bridge.json`；真机剪贴板 live 测试结束后还需确认无残留剪贴板实例、临时 `adb reverse` 和 `borrowmic-clip*.jar`；可能残留失效的 `bin\adb-server.json` 属正常。

## 常用命令

在项目根目录执行：

```powershell
.\build.ps1                          # 构建 BorrowMic.exe 与 BorrowMicUI.exe
gofmt -l .
go vet ./...
go test -count=1 ./...               # 单元与 Mock 端到端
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

# 手动排查 ADB 时必须同时设置两个环境变量，结束后关闭临时 server
$env:ANDROID_ADB_SERVER_PORT = '15037'
$env:ADB_MDNS_AUTO_CONNECT = '0'
.\scrcpy\adb.exe devices -l
.\scrcpy\adb.exe kill-server
```

不要运行 `.\scrcpy\adb.exe pair --help`（可能等待交互输入）。Mock 测试位于 `internal/app/testdata/mock`，通过 `MOCK_STATE_DIR` 下的 `devices.txt`、`mdns.txt`、`scrcpy-modes.txt` 等文件驱动。

## 验收记录（仅维护者本地）

`Docs/验收记录.md` 是本项目维护者的本地验收记录，不纳入 Git；公开仓库中不存在该文件属于正常情况。克隆公开仓库后不需要创建或提交这个文件。

如果本地存在 `Docs/验收记录.md`，每次完成新功能、缺陷修复或用户可见行为变更并按下方要求测试后，必须在文件末尾追加一条记录，至少包含：

- 日期
- 改动摘要
- 测试环境
- 执行的自动测试命令及结果
- 真机 / 手动验证结果
- 尚未验证的事项或备注

只记录实际执行过的测试；未验证的内容必须明确标注。不要把验收记录的具体内容、单台测试机的设备名或测试数据写入 `README.md`、`AGENTS.md`、`Docs/使用说明.md` 等公开文档。

## 验证与 Git 约定

- 修改后至少通过 `gofmt -w .`、`go vet ./...`、`go test -count=1 ./...`、`.\build.ps1` 和 `.\BorrowMic.exe --version`。
- 改音频逻辑：运行真实音频 live 测试或 `-Probe`，确认默认播放未变、默认录音恢复、备份删除。
- 改 ADB server / Job / 子进程清理：除 Mock 集成测试外，再运行真实 ADB live 测试；能连接真机时验证正常退出与强关后无残留进程。
- 改设备/状态逻辑：运行 `.\BorrowMic.exe -Status`，确认无误写、默认音频正常且退出后无临时 15037 server。
- 改剪贴板逻辑：至少运行 `internal/winclip` 与 `internal/clipbridge` 的单元测试及主流程/`-Clipboard` 的 Mock 集成测试；能连接真机时在亮屏解锁状态运行 `TestLiveClipboardSync`，并验证 ADB 重连后剪贴板实例随新序列号重启；锁屏/息屏场景只能验证不打印误导日志，不得声称支持锁屏同步。
- 只有真机实测后才能声称对应真机场景通过；测试结果按上方“验收记录（仅维护者本地）”的要求更新。
- 仓库为独立 Git 仓库，主分支 `main`。按一个完整可验证的改动提交，信息用 `<type>(<scope>): <中文摘要>`；不提交 `BorrowMic.exe`、`bin/`、`config.json`、`dist/`、日志或临时文件；`scrcpy/` 是唯一随仓库跟踪的第三方二进制目录。需要并行副本时使用 worktree 并完整复制忽略资源，不要用 Junction 共享 `scrcpy/` 或 `config.json`。
- 发布流程：更新 `internal/app/app.go` 的 `Version`（升级 scrcpy 时同步 `scripts/scrcpy.lock.json` 并替换 `scrcpy/`），提交后推送 `v*` 标签；GitHub Actions 使用 `windows-latest` 运行测试，并通过 `scripts/package-release.ps1` 生成和上传 Release 资产。