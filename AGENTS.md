# AGENTS.md
本文件供在此仓库工作的 AI 编程代理阅读。项目介绍见 `README.md`，完整使用说明见 `Docs/使用说明.md`。**改代码前先按「按改动定位文档」路由表读完对应领域文档；实现细节以领域文档为准，新增规则写入对应领域文档，不要继续堆进入口。** 保持本文件简短，不写过程性状态、单台测试机细节或完整函数清单。
## 项目概览
BorrowMic（借麦）是把 Android 11+ 手机当作 Windows 电脑麦克风的本地工具，并支持电脑端发起的剪贴板同步与文件互传。
- 手机端不安装 App、不使用浏览器或扫码页面；用 `scrcpy\` 自带便携版（`scrcpy.exe`/`adb.exe`/`scrcpy-server`）以 shell 身份调用 Android `AudioRecord` 采音。
- 电脑端两个 Windows x64 GUI 程序（`CGO_ENABLED=0`，无看门狗）：`BorrowMic.exe` 是纯 Go 无窗口后台（采音/剪贴板/文件互传/托盘合一，不 import Wails）；`BorrowMicUI.exe` 是按需启动的 Wails v3 + WebView2 多 Tab 设置页，关闭即退出并释放 WebView2；两者必须同目录，启动前必须通过后台日志桥确认后台正在运行（否则以退出码 1 退出）。
- 无参数运行 `BorrowMic.exe` 进入桌面模式，单实例互斥量 `Local\BorrowMicTray`；`StartInTray=true` 或 `-Tray` 只驻留托盘。关闭设置窗口后台继续（传输继续），唯一正常退出是托盘“退出”（不调用 `adb disconnect`）。模式/CLI 参数/托盘细节见 [桌面与设置页](Docs/开发/桌面与设置页.md)。
## 技术栈与目录地图
Go 1.27.5，模块 `borrowmic`。后台仅依赖标准库 + `golang.org/x/sys`，不引用 Wails；设置页依赖 `github.com/wailsapp/wails/v3 v3.1.0`（及 `coder/websocket`、`purego`、`go-ole`、`godbus`、`x/term` 等）；Windows 集成使用 Go 系统调用、COM 和 WinRT；子进程清理用 Job Object。

| 路径 | 职责（细节见对应领域文档） |
| --- | --- |
| `cmd/borrowmic/` | 程序入口、版本输出、解析参数和出错暂停 |
| `cmd/borrowmic-ui/` | Wails v3 设置页入口、`UIService` 包装、嵌入 `web/` 与生成的 `web/bindings/` |
| `internal/cli/` | 参数定义、校验、桌面模式判定与 Usage |
| `internal/config/` | `config.json` 读写、兼容旧字段、原子保存与损坏备份 |
| `internal/console/` | 控制台 Unicode 输出（`WriteConsoleW`）、桌面日志转发（`NewLogOnly`） |
| `internal/win/` | 进程/端口查询、COM 辅助、Job Object、挂起创建子进程与逐行输出 |
| `internal/audio/` | 音频端点发现、默认录音备份/切换/恢复、按应用输出路由、ffmpeg 回环探测 |
| `internal/winclip/` | Windows 剪贴板纯文本读写与序列号轮询 |
| `internal/clipbridge/` | 独立剪贴板 scrcpy-server 控制通道、协议编解码与双向同步循环 |
| `internal/filetransfer/` | 单任务文件互传管理器：枚举/预建目录/逐文件完整路径、进度/汇总/取消 |
| `internal/adb/` | 专用 ADB server 生命周期、设备发现、mDNS、配对、无线存档与重连身份校验 |
| `internal/scrcpy/` | scrcpy 参数、启动、警告过滤、按应用路由轮询与退出码传递 |
| `internal/session/` | `bin\session.lock` 原子抢锁、失效锁清理与会话识别 |
| `internal/settings/` | 设置页后端（不依赖 Wails）：配置合并、设备/配对/连接、日志、目录浏览、文件互传转发 |
| `internal/uibridge/` | 后台日志环形缓冲、本机回环 HTTP 桥（会话/功能/文件互传端点）与发现文件 |
| `internal/tray/` | 纯 Go Windows 托盘、单实例互斥量、拉起并优雅关闭设置窗口 |
| `internal/brandicon/` | 内嵌图标资源（`icon.png`/`tray.png`/`icon.ico`） |
| `internal/app/` | 无窗口桌面后台、`desktopSessionManager`、设备会话层、功能控制器与 CLI 分支 |
| `scripts/` | 发布打包脚本与 scrcpy 官方包版本/校验清单 |

`scrcpy/` 是随仓库固定提供的上游 Windows x64 便携包（含 `LICENSE.txt`），保持原样，升级整体替换并同步 `scripts/scrcpy.lock.json`（版本/文件名/URL/SHA-256）。启动脚本只用 CMD + `%~dp0` 相对路径，不引入绝对路径 `.lnk`。Git 忽略 `BorrowMic.exe`、`BorrowMicUI.exe`、`bin/`、`config.json`、`dist/`。`build.ps1` 以 `-H windowsgui` 构建主程序、以 `-tags production -H windowsgui` 构建 UI 并恢复 Go 环境变量；`scripts/package-release.ps1` 供本地与 CI 打包，发布资产必须同时包含两个 exe；`cmd/borrowmic-ui/web/` 是无构建步骤静态页，JS bindings 由 Wails v3 CLI 生成并提交。
## 核心流程
1. 抢 `bin\session.lock`，清理残留 scrcpy/adb shell；如有残留 `bin\audio-state.json` 先恢复默认录音。
2. 初始化专用 15037 ADB server（关闭 mDNS 自动连接），校验/更新 `bin\adb-server.json` 并纳入独立 Job。
3. 解析设备：Auto 优先 USB（USB 不参与无线健康探测）；无线启动先实时 `getprop` 验证在线健康与身份，否则 mDNS 优先、旧地址低频兜底；要求 Android SDK ≥30。细节见 [连接与ADB](Docs/开发/连接与ADB.md)。
4. 查找虚拟声卡，备份默认录音、切换 Capture 角色 0/1/2 并轮询校验；失败按约束回滚。细节见 [音频与探测](Docs/开发/音频与探测.md)。
5. 挂起创建 `scrcpy.exe`，纳入独立 Job 后恢复运行；按应用路由输出；处理断线自动重连。
6. 剪贴板另起仅控制通道实例（独立 jar `/data/local/tmp/borrowmic-clipboard.jar`、独立 `adb reverse` 与独立 Job）：桌面由功能控制器按需启停，CLI 用 `clipboardRunner`/`-Clipboard`；断线重连按新设备代次重启。细节见 [剪贴板](Docs/开发/剪贴板.md)。
7. 文件互传收到 `StartTransfer` 后枚举全部文件并预建目录，再逐文件执行 `adb -s <serial> push -Z <本地完整文件> <手机完整目标文件>`（同名覆盖）或 `pull -a -Z <手机完整文件> <电脑最终完整文件>`（本地同名自动重命名）；严格单任务，关闭开关/切换/断线/退出取消并回收子进程；不执行媒体扫描或归档。细节见 [文件互传](Docs/开发/文件互传.md)。
8. 桌面模式由 `desktopSessionManager` 编排设备层与功能层；退出恢复默认录音并校验，关闭 ADB server Job，释放锁；强杀由 Windows 关闭 Job 句柄清理。配置统一走 `config.Update`（命名互斥量 `Local\BorrowMicConfig` + 原子保存），字段合并与 CLI 分支细节见各领域文档。
## 全局红线（不可回退）
- 只用 `scrcpy\` 内 `scrcpy.exe`/`adb.exe`；不得引入手机 App/浏览器/扫码页面、全局 adb、全局命令安装、驱动安装、修改系统音频端点列表、第三方虚拟声卡、root/无障碍/常亮锁屏方案；不把锁屏剪贴板描述为可用。
- 桌面唯一正常退出入口是托盘“退出”；关闭设置窗口不得实现为退出进程；`BorrowMicUI.exe` 无后台运行必须以退出码 1 退出，托盘保持纯 Go、不 import Wails/WebView2；无参数桌面模式不创建控制台窗口。
- 专用 ADB server 只用 15037 与 `ANDROID_ADB_SERVER_PORT=15037`/`ADB_MDNS_AUTO_CONNECT=0`/`ADB_BURST_MODE=1`，绝不触碰 5037；不引入看门狗或 `targetSerial`；仅手动「断开所有」/切换/会话自然失败清理时调用无参数 `adb disconnect`，正常退出和取消等待不调用；USB 不参与无线健康探测。
- scrcpy 与 ADB server 各用独立 `KILL_ON_JOB_CLOSE` Job，不共用；scrcpy 必须挂起创建、纳入 Job 后再恢复主线程，纳管失败继续运行但明确告警。
- 音频正常只切默认录音（Capture 0/1/2），不改默认播放；唯一例外是 `-Probe`（临时切 Render[0]/Render[1] 并在结束/失败时恢复），`RestoreAudioDefaults` 也恢复旧备份中的 Render 项；`bin\audio-state.json` 原子写入，恢复失败保留备份；`SwitchAudioToVirtual` 已写备份后任一步失败必须自动回滚，回滚失败保留备份并报错。
- 剪贴板不得复用采音实例：控制通道 socket 与 `scrcpy.exe` 一对一，仅控制通道（`video=false audio=false control=true clipboard_autosync=true`）、独立 jar/reverse/Job，退出清理 reverse 与设备 jar；锁屏/息屏不打印误导性的“电脑 → 手机”成功日志（检测失败或字段缺失时默认保留日志）。
- 文件互传只电脑端发起、方案 B 按需子进程、严格单任务；**push 同名直接覆盖且显著提示不可撤销，pull 本地同名自动重命名且不覆盖**；必须枚举文件/预建目录/逐文件传完整路径以规避 Windows adb 中文 basename 截断；显式 `-Z` 关压缩、pull `-a` 保留时间戳、`--sync` 不可用；未开启/未生效/后台断开时前端禁用并拦截全部选择/拖入；列表固定高度虚拟滚动不截断，手机目录弹窗复用同一滚动。
- 状态文件 `bin\adb-server.json` 与 `config.json` 原子写入；`config.Load` 损坏备份（`.corrupt-*`）；`-Status` 只读，不抢锁/不改音频/不写文件/不生成损坏备份，原本无 15037 且无活动会话时清理查询临时 server，配置损坏或缺 scrcpy/adb/虚拟声卡退出码 1。
- 改 `UIService` 暴露方法或 JSON 模型必须重生成 bindings；`settings` 只读语义、`GetState` 只在后台存活时查询 USB、删除活跃/连接中/重连中无线必须拒绝、固定 UI 文案与模态/轮询规则遵守对应领域文档。
## 按改动定位文档
| 改动触发词/路径 | 必读文档 |
| --- | --- |
| 桌面后台/启动与 CLI 参数/托盘/窗口/会话编排/配置互斥/日志桥/设置页与 `UIService` UI | [Docs/开发/桌面与设置页.md](Docs/开发/桌面与设置页.md) |
| 专用 ADB server/设备发现/配对/无线/USB/重连/身份校验/`-Pair`/`-Status` | [Docs/开发/连接与ADB.md](Docs/开发/连接与ADB.md) |
| 虚拟声卡/默认设备/按应用路由/`scrcpy.exe`/`-Probe`/`-RestoreAudio`/ffmpeg | [Docs/开发/音频与探测.md](Docs/开发/音频与探测.md) |
| 剪贴板/锁屏判断/协议/`-Clipboard`/`-NoClipboard` | [Docs/开发/剪贴板.md](Docs/开发/剪贴板.md) |
| 文件互传/传输命令/目录记忆/下载目录/进度取消/文件互传 Tab UI | [Docs/开发/文件互传.md](Docs/开发/文件互传.md) |
| 文档/构建/发布/Git/验收记录 | 本文件对应章节 |

跨领域改动先读本文件全局红线，再按路由读多篇；领域文档用相对链接互引，同一细节只保留一处完整说明。

## 常用命令
在项目根目录执行：

```powershell
.\build.ps1                          # 构建 BorrowMic.exe 与 BorrowMicUI.exe
gofmt -l .
go vet ./...
go test -count=1 -timeout 400s ./...   # 单元与 Mock 端到端（internal/app 完整套件可能超过 3 分钟）
wails3 generate bindings -b -d cmd/borrowmic-ui/web/bindings ./cmd/borrowmic-ui   # 仅修改设置页服务接口后需要
.\BorrowMic.exe --version
.\BorrowMic.exe -Status
.\BorrowMic.exe -Probe                # 需要 ffmpeg
.\BorrowMic.exe -RestoreAudio
.\BorrowMic.exe -Pair
.\scripts\package-release.ps1 -Version 1.0.1   # 生成 dist/ 发布资产（需要先构建）
```
真实环境 live 测试（音频/ADB/剪贴板）命令、Mock 状态文件说明与手动 ADB 排障命令见对应领域文档。不要运行 `.\scrcpy\adb.exe pair --help`（可能等待交互输入）。
## 验收记录（仅维护者本地）
`Docs/验收记录.md` 是维护者本地验收记录，不纳入 Git；公开仓库中不存在该文件属于正常情况，克隆公开仓库后不需要创建或提交。若本地存在，每次完成新功能、缺陷修复或用户可见行为变更并按本文及领域文档要求测试后，必须追加一条记录，至少包含：日期、改动摘要、测试环境、执行的自动测试命令及结果、真机/手动验证结果、尚未验证事项或备注。只记录实际执行过的测试，未验证内容明确标注；不要把验收记录具体内容、单台测试机设备名或测试数据写入 `README.md`、`AGENTS.md`、`Docs/使用说明.md` 等公开文档。
## 验证、Git 与发布约定
- 修改后至少通过 `gofmt -w .`、`go vet ./...`、`go test -count=1 ./...`、`.\build.ps1` 和 `.\BorrowMic.exe --version`；各领域额外验证（音频/ADB/剪贴板/文件互传/桌面设置页）见路由表对应文档。
- 只有真机实测后才能声称对应真机场景通过；测试结果按上方「验收记录」更新。
- 公开文档：不把单台测试机设备名、探测数值或日期结论写进公开文档；未真机验证不得写成已验证。`README.md` 不引用 `AGENTS.md`；用户可见行为变化同步更新 `README.md` 和 `Docs/使用说明.md`。`README.md` 面向桌面软件用户，不介绍命令行运行方式或参数（构建命令除外）；命令行参数仅作为排障/维护附录写在《使用说明》中，不定位为对外集成接口。新增用户可见功能时，`README.md` 开头简介和「功能特点」必须同步体现新功能（当前简介需覆盖手机麦克风、剪贴板同步与文件互传），开头简介不写两个 exe 分工或 `BorrowMicUI.exe` 是设置页等实现细节。
- Git：仓库为独立 Git 仓库，主分支 `main`；按一个完整可验证的改动提交，信息用 `<type>(<scope>): <中文摘要>`；不提交 `BorrowMic.exe`、`BorrowMicUI.exe`、`bin/`、`config.json`、`dist/`、日志或临时文件；`scrcpy/` 是唯一随仓库跟踪的第三方二进制目录。并行副本用 worktree 并完整复制忽略资源，不用 Junction 共享 `scrcpy/` 或 `config.json`。
- 发布：更新 `internal/app/app.go` 的 `Version`（升级 scrcpy 时同步 `scripts/scrcpy.lock.json` 并整体替换 `scrcpy/`），提交后推送 `v*` 标签；GitHub Actions 在 `windows-latest` 运行测试并用 `scripts/package-release.ps1` 生成上传 Release 资产。