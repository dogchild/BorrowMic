# 连接与 ADB

> 何时阅读：修改专用 ADB server、设备发现/配对/连接、无线启动与重连、USB 校验、身份匹配、`bin\adb-server.json`、`-Pair`/`-Status`，或排查 ADB 超时与残留时先读本文。

覆盖路径：`internal/adb/`、`internal/session/`（会话锁）、`internal/settings/` 连接/设备部分、`internal/app/` 设备会话层、`internal/cli/` 的 `-Pair`/`-Status` 部分、`scrcpy\adb.exe` 相关调用。

关联文档：[桌面与设置页](桌面与设置页.md)（桌面编排、`config.Update`、设置页服务/轮询契约、会话清理顺序）、[音频与探测](音频与探测.md)、[剪贴板](剪贴板.md)、[文件互传](文件互传.md)。

## 专用 ADB server 与环境

- 专用 ADB server 使用 `ANDROID_ADB_SERVER_PORT=15037`、`ADB_MDNS_AUTO_CONNECT=0`、`ADB_BURST_MODE=1`（`SetEnv` 设置）；只操作 15037，绝不触碰 5037 的其他 server。关闭 mDNS 自动连接，但按需显式执行 `adb mdns services`。
- 初始化专用 15037 ADB server，校验/更新 `bin\adb-server.json`（原子写入）并纳入独立 Job；不引入看门狗或 `targetSerial`。
- 重连中的 `serverGuard.restart` 只重启专用 15037 server 并重新纳管 PID，不绕过 marker/Job；重启后的 server 同步更新 `bin\adb-server.json`，并纳入同一退出清理 Job。
- 手动断开/切换/会话自然失败清理调用无参数 `adb disconnect` 的规则见[桌面与设置页](桌面与设置页.md)「会话编排」；正常退出不调用，由 ADB server 关闭自然断开无线连接。
- `-Status` 只读查询时，原本没有 15037 server 且无活动会话，清理查询临时拉起的 server（避免留下无人纳管的 server）。

## 会话锁与启动清理

- 抢 `bin\session.lock`（原子抢锁、失效锁清理与会话识别）；启动时清理残留 scrcpy/adb shell；如有残留 `bin\audio-state.json` 先恢复默认录音。
- `-Clipboard` 与主会话共用会话锁；`-Status` 不抢锁；`-RestoreAudio` 会清理失效锁并恢复音频（见[音频与探测](音频与探测.md)）。
- 会话锁守卫互斥量的同线程/守卫内检查规则见[桌面与设置页](桌面与设置页.md)「配置、迁移与并发安全」；不要在会话锁守卫外检查失效、删除、写入或释放，避免 TOCTOU 误删新锁。

## 设备发现与启动/手动连接

- Android 11+，要求 Android SDK ≥30（SDK 30 设备会提示解锁要求）。设备解析 `Auto` 优先 USB；USB 不参与无线健康探测；USB 防双采由单活动会话停止旧 scrcpy/剪贴板保证；USB 按序列号获取 getprop，不保存、不提供删除，拔出后消失。
- 无线启动自动连接：先用实时 `getprop`（1.5 秒）确认已在线的无线设备健康且与存档身份匹配（跳过半开/陈旧 transport，无响应设备冷却 2 秒），健康则复用；否则 mDNS 优先（同 IP 优先，候选 connect 2 秒、验收等待 2 秒）；没有可验收候选才用 `LastWirelessAddress` 每 5 秒兜底（跳过刚试过的 mDNS 候选地址）。
- 手动「连接」无线只查目标那一条已保存记录（或其 mDNS 候选），不得遍历 `PairedDevices`；保存地址优先，但 `connect` 限时 2 秒、`getprop` 限时 1.5 秒；旧地址返回 `already connected` 或 transport 半开/身份不匹配时在有界时间内清理（`DisconnectAll`）并标记该地址本次不再重试，再继续 mDNS 新端口，不能饿死 mDNS。
- 手动「连接」USB 目标必须在当前在线 USB 中按序列号经 `getprop` 校验。
- 点击已保存行的「连接」是一键切换：先停止当前会话、无参数 `adb disconnect`、再只连接目标；详细清理顺序见[桌面与设置页](桌面与设置页.md)「会话编排」。
- 手动断开/切换只在本次后台进程内抑制自动重连，不写配置；`disconnected` 状态下热更新功能开关也不得自动重连，直到手动点击某台设备的「连接」。
- 配对：`-Pair` 不重启/关闭 ADB server；地址输入支持空格分隔 IP 与端口并自动补全本机内网 IPv4 前缀；配对后只自动连接与配对地址同 IP 的 mDNS 候选。`ConnectDevice(address)`（设置页配对面板）只负责连接并保存，要采音仍需在已保存行点击「连接」。
- 配对结果的落档链路：CLI `-Pair` 的 `InvokeWirelessPair` 与设置页 `finishConnectJob` 通过 `adb.SavePairedResult` 保存，CLI `-Pair` 只合并配对结果（配置合并见[桌面与设置页](桌面与设置页.md)）。

## 已保存无线记录、落档时机与身份匹配

- 任何无线连接成功先落档再检查 SDK/虚拟声卡：自动/手动连接与重连经 `saveConnectedDevice`/`adb.RecordWirelessConnection`，配对经 `adb.SavePairedResult`；USB 不保存。`LastWirelessAddress` 只写 `IP:端口`。
- 旧版只有 `LastWirelessAddress/LastSerial` 的记录由 `adb.EnsureLegacyWirelessSaved` 迁移为地址型 `PairedDevices`；`settings.GetSavedState` 发现旧记录时先在内存迁移并尝试经 `config.Update` 补写回 `PairedDevices`（仅首次，写回失败仍显示内存迁移结果）。
- `SavedDeviceMatches` 精确规则：
  - 设备须为无线且 `getprop` 返回 `SDK>0`；
  - 含硬件序列号的存档（ID 非 `IP:port`）必须与 `getprop` 序列号匹配；仅当 `getprop` 未返回序列号时才回退比较 `dev.Serial == id`；
  - 只有旧式仅地址/地址型 ID 记录才允许按地址或型号兼容匹配；型号匹配要求 `IsIPPortSerial(id)` 且记录与当前型号均非空且相等。
- 不得把未存档的在线无线混入设置页设备列表；连接页/设置页首屏与实时查询契约（`GetSavedState`/`GetState`、无线默认离线、不逐个查询无线/getprop、USB getprop 按序列号缓存）见[桌面与设置页](桌面与设置页.md)「`settings` 服务契约与轮询条件」。

## 有线/无线重连（`WaitDeviceReconnect`）

- 锁屏/解锁时部分厂商可能重启 adbd，端口和序列号形式可能变化。`WaitDeviceReconnect` 只锁定断开前的设备，绝不遍历 `PairedDevices`。
- 重连身份校验：优先取 `getprop` 的 `ro.serialno`（缺失回退 `ro.boot.serialno`）；候选设备须 `SDK>0`；断开前取得过硬件序列号时要求候选设备序列号一致，断开前未取得过时才允许按型号（再不行按连接序列号）兼容确认；返回后仍复检 SDK ≥30。
- 无线重连：立即并每 2 秒执行 `adb mdns services`（优先同 IP、允许其他 IP，每轮最多 4 个候选）；保存的旧 `IP:旧端口` 仅在 mDNS 5 秒后且本轮无可验收候选时每 8 秒兜底（connect 2 秒）；不前置探测旧 transport。
- 所有候选（含旧地址 `already connected`）只在 connect 后对候选地址执行 1.5 秒实时 `getprop`（`SDK>0` 且身份匹配）验收，通过后才写回 `LastWirelessAddress` 并返回 `DeviceInfo`。
- 自愈重启：连续 6 秒没有候选通过完整验收且剩余时间足够约 5 秒限时重启时，经应用层回调重启专用 15037 server 清空陈旧缓存；重启后清空本地候选节流并立即重新发现，但不延长 deadline、不重置旧地址节流。`WaitDeviceReconnect` 重启 server 的 ctx 必须从调用方派生。
- USB 不参与重启/IP/mDNS，只查原序列号是否重现并按 1 秒节流 `getprop`。
- `ConnectSavedWireless` 失败/超时需清理残留不匹配 transport；配对落档与手动连接规则见上。

## `-Pair`、`-Status` 与命令行排障

- `-Pair`/`-Status` 是独立命令行分支，不启动桌面后台；`-Pair` 的配对规则见「设备发现与启动/手动连接」。
- `-Status`（状态页）保持只读并输出 `ClipboardSync`、`MicEnabled`、`FileTransfer` 与 `PairedDevices` 数量；不抢锁、不改音频、不写文件；使用只读配置加载，不生成 `.corrupt-*` 或修改文件。原本没有 15037 server 且无活动会话时，清理查询临时拉起的 server。
- 配置损坏、缺少 scrcpy/adb 或找不到虚拟声卡时，`-Status` 退出码 1。
- 手动排查 ADB 必须同时设置三个环境变量，结束后关闭临时 server：

```powershell
$env:ANDROID_ADB_SERVER_PORT = '15037'
$env:ADB_MDNS_AUTO_CONNECT = '0'
$env:ADB_BURST_MODE = '1'
.\scrcpy\adb.exe devices -l
.\scrcpy\adb.exe kill-server
```

- 不要运行 `.\scrcpy\adb.exe pair --help`（可能等待交互输入）。

## ADB 超时与常见坑

- 所有 ADB 命令必须有界：`adb.RunContext` 设 `WaitDelay=1s`；`GetDevices` 3 秒、mDNS 发现 3 秒（每轮最多 connect 4 个候选）、常规 `adb connect` 5 秒、启动/手动无线候选 `adb connect` 2 秒且 `getprop` 1.5 秒、`adb pair` 20 秒；`WaitDeviceReconnect` 重启 server 的 ctx 必须从调用方派生。
- `-Status`、设置页设备查询、剪贴板锁屏 `dumpsys`、探测 ffmpeg、scrcpy 版本检测等外部命令同样要有超时。
- 常见坑速查：
  - 无线启动先实时 `getprop` 健康+身份校验，再 mDNS 同 IP 优先，最后旧地址每 5 秒兜底；手动连接不能遍历全部 `PairedDevices`，旧地址失败/半开需有界清理并标记本次不再重试，再继续 mDNS。
  - `WaitDeviceReconnect` 与手动连接是独立逻辑；重连不前置探测旧 transport，所有候选 connect 后必须 1.5 秒实时 `getprop` 验收；6 秒无完整验收且剩余时间足够才重启专用 server。
  - 残留失效的 `bin\adb-server.json` 属正常；不要让 `-Status` 或设置页在后台未运行时自行拉起 15037 server。

## 验证与清理

- 改 ADB server/Job/子进程清理：除 Mock 集成测试外再运行真实 ADB live 测试；能连真机时验证正常退出与强关后无残留进程。
- 改设备/状态逻辑：运行 `.\BorrowMic.exe -Status`，确认无误写、默认音频正常且退出后无临时 15037 server。
- 真实 ADB live 测试命令：

```powershell
$env:BORROWMIC_LIVE_ADB_TEST = '1'; go test ./internal/adb -run Live -v; Remove-Item Env:BORROWMIC_LIVE_ADB_TEST
```

- 测试后清理：确认无残留 15037 `adb.exe fork-server`、`BorrowMic.exe`、`scrcpy.exe`、`bin\session.lock`、`bin\ui-bridge.json`、`bin\audio-state.json` 等；真机测试不得写入未验证结论。