import { Events, Window as WailsWindow } from "/wails/runtime.js";
import { UIService } from "./bindings/borrowmic/cmd/borrowmic-ui/index.js";

const $ = (id) => document.getElementById(id);

const els = {
  version: $("version"),
  backendBadge: $("backend-badge"),
  tabs: Array.from(document.querySelectorAll(".tab")),
  panels: {
    connect: $("panel-connect"),
    features: $("panel-features"),
    filetransfer: $("panel-filetransfer"),
    logs: $("panel-logs"),
  },
  adbWarning: $("adb-warning"),
  connectHelpBtn: $("connect-help-btn"),
  connectHelpPopover: $("connect-help-popover"),
  refreshBtn: $("refresh-btn"),
  sessionBar: $("session-bar"),
  sessionSpinner: $("session-spinner"),
  sessionTitle: $("session-title"),
  sessionDetail: $("session-detail"),
  disconnectAll: $("disconnect-all"),
  deviceList: $("device-list"),
  pairToggle: $("pair-toggle"),
  pairPanel: $("pair-panel"),
  pairForm: $("pair-form"),
  pairAddr: $("pair-addr"),
  pairCode: $("pair-code"),
  pairStart: $("pair-start"),
  pairCancel: $("pair-cancel"),
  pairLanHint: $("pair-lan-hint"),
  pairFormError: $("pair-form-error"),
  pairStatus: $("pair-status"),
  pairSpinner: $("pair-spinner"),
  pairMessage: $("pair-message"),
  pairLogs: $("pair-logs"),
  connectForm: $("connect-form"),
  connectAddr: $("connect-addr"),
  connectStart: $("connect-start"),
  connectCancel: $("connect-cancel"),
  connectFormError: $("connect-form-error"),
  chkMic: $("chk-mic"),
  chkClip: $("chk-clip"),
  chkFile: $("chk-file"),
  chkTrayOnly: $("chk-tray-only"),
  featureSave: $("feature-save"),
  featureStatus: $("feature-status"),
  logsAutoScroll: $("logs-autoscroll"),
  logsClear: $("logs-clear"),
  logsStatus: $("logs-status"),
  logsView: $("logs-view"),
  toast: $("toast"),
  app: document.querySelector(".app"),
  titlebar: document.querySelector(".titlebar"),
  winMin: $("win-min"),
  winMax: $("win-max"),
  winClose: $("win-close"),
  deleteBackdrop: $("delete-backdrop"),
  deleteDialog: $("delete-dialog"),
  deleteModel: $("delete-device-model"),
  deleteSerial: $("delete-device-serial"),
  deleteAddress: $("delete-device-address"),
  deleteCancel: $("delete-cancel"),
  deleteConfirm: $("delete-confirm"),
  ftBanner: $("ft-banner"),
  ftPushDrop: $("ft-push-drop"),
  ftPushPickFiles: $("ft-push-pick-files"),
  ftPushPickFolder: $("ft-push-pick-folder"),
  ftPushClear: $("ft-push-clear"),
  ftPushCount: $("ft-push-count"),
  ftPushList: $("ft-push-list"),
  ftQuickButtons: Array.from(document.querySelectorAll(".ft-quick")),
  ftPushBrowse: $("ft-push-browse"),
  ftPushRemoteDir: $("ft-push-remote-dir"),
  ftPushStart: $("ft-push-start"),
  ftPullPickPhone: $("ft-pull-pick-phone"),
  ftPullClear: $("ft-pull-clear"),
  ftPullCount: $("ft-pull-count"),
  ftPullList: $("ft-pull-list"),
  ftPullLocalDir: $("ft-pull-local-dir"),
  ftPullPickFolder: $("ft-pull-pick-folder"),
  ftPullStart: $("ft-pull-start"),
  ftTaskCard: $("ft-task-card"),
  ftTaskBadge: $("ft-task-badge"),
  ftTaskEmpty: $("ft-task-empty"),
  ftTaskBody: $("ft-task-body"),
  ftTaskKind: $("ft-task-kind"),
  ftTaskStatus: $("ft-task-status"),
  ftProgress: $("ft-progress"),
  ftProgressFill: $("ft-progress-fill"),
  ftTaskCurrent: $("ft-task-current"),
  ftTaskPercent: $("ft-task-percent"),
  ftTaskBytes: $("ft-task-bytes"),
  ftTaskSpeed: $("ft-task-speed"),
  ftTaskElapsed: $("ft-task-elapsed"),
  ftTaskSummary: $("ft-task-summary"),
  ftTaskError: $("ft-task-error"),
  ftCancel: $("ft-cancel"),
  phoneDirBackdrop: $("phone-dir-backdrop"),
  phoneDirDialog: $("phone-dir-dialog"),
  phoneDirTitle: $("phone-dir-title"),
  phoneDirHint: $("phone-dir-hint"),
  phoneDirClose: $("phone-dir-close"),
  phoneDirUp: $("phone-dir-up"),
  phoneDirPath: $("phone-dir-path"),
  phoneDirRefresh: $("phone-dir-refresh"),
  phoneDirList: $("phone-dir-list"),
  phoneDirError: $("phone-dir-error"),
  phoneDirCancel: $("phone-dir-cancel"),
  phoneDirCurrent: $("phone-dir-current"),
  phoneDirConfirm: $("phone-dir-confirm"),
};

const ACTIVE_STATES = ["pairing", "discovering", "connecting"];
const PHONE_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="6" y="2.5" width="12" height="19" rx="2.5"/><path d="M10.5 18.5h3"/></svg>';
const MAX_LOG_LINES = 800;
const CONNECT_POLL_MS = 1500;
const LOG_POLL_MS = 1500;
const TRANSFER_ACTIVE_POLL_MS = 250;
const TRANSFER_IDLE_POLL_MS = 1500;
const FT_DEFAULT_REMOTE_DIR = "/sdcard/Download";
const FT_VROW_H = 28;
const PHONE_DIR_VROW_H = 34;
const VIRTUAL_BUFFER_ROWS = 3;

let state = null;
let pairStatus = { state: "idle", message: "", logs: [] };
let pairPanelOpen = false;
let connectMode = false;
let featureSaving = false;
let featureDirty = false;
let featureError = "";
let featureDraft = { mic: true, clip: true, file: false, tray: false };
let featureBaseline = { mic: true, clip: true, file: false, tray: false };
let connectRequestBusy = false;
let disconnectBusy = false;
let toastTimer = 0;
let deleteDialogDevice = null;
let deleteDialogBusy = false;
let deleteDialogPrevFocus = null;
let deleteBackdropArmed = false;
let connectHelpOpen = false;

// 多 Tab：日志 Tab 懒加载显示，但后台从启动起持续写入内存缓冲；首次打开会全量补齐。
let activeTab = "connect";
let logsLoaded = false;
let logsPolling = false;
let logsTimer = 0;
let logsLastSeq = 0;
let logsInstance = "";
let logsBackendAlive = false;
let connectTimer = 0;
let stateRefreshing = false;
let stateRefreshed = false;
let stateRefreshQueued = false;
let stateRefreshQueuedSilent = true;
let stateRefreshPromise = null;
let lastDevicesKey = "";
let lastRenderKey = "";
let windowReadySent = false;

// 文件互传页面状态（仅界面选择，真正任务由后台持有；关闭窗口后任务继续，重开通过轮询恢复）。
let ftPushPaths = [];
let ftPushKinds = new Map();
let ftPushTree = newFtTreeState();
let ftPushRemoteDir = FT_DEFAULT_REMOTE_DIR;
let ftPushRemoteDirTouched = false;
let ftPullPaths = [];
let ftPullKinds = new Map();
let ftPullTree = newFtTreeState();
let ftPullLocalDir = "";
let ftPullLocalDirTouched = false;
let ftLocalDirInitialized = false;
let ftRequestBusy = false;
let transferState = normalizeTransferState(null);
let transferPollTimer = 0;
let transferPollInFlight = false;
let ftStateTimer = 0;
let phoneDir = null;
let phoneDirPrevFocus = null;

// 最大化启动时窗口以隐藏方式创建；等首屏数据 render 完成并留出一帧绘制时间后再通知后端显示，
// 避免窗口先以空背景出现、随后才填充内容。隐藏窗口里 rAF 可能被暂停，用定时器兜底。
function notifyWindowReady() {
  if (windowReadySent) return;
  windowReadySent = true;
  const paintReady = new Promise((resolve) => {
    let settled = false;
    let timer = 0;
    const finish = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve();
    };
    timer = setTimeout(finish, 60);
    if (typeof requestAnimationFrame === "function") {
      requestAnimationFrame(() => requestAnimationFrame(finish));
    }
  });
  const fontsReady =
    document.fonts && document.fonts.ready
      ? Promise.race([
          document.fonts.ready.catch(() => {}),
          new Promise((resolve) => setTimeout(resolve, 120)),
        ])
      : Promise.resolve();
  Promise.all([fontsReady, paintReady])
    .then(() => UIService.NotifyWindowReady())
    .catch(() => {});
}

function errText(e) {
  if (!e) return "未知错误";
  if (typeof e === "string") return e;
  return e.message || String(e);
}

// 无边框窗口的自定义顶栏：窗口按钮通过 Wails runtime 控制，图标随窗口最大化状态同步。
function syncWindowMaximiseUi(maximised) {
  const isMaximised = !!maximised;
  document.documentElement.classList.toggle("window-maximised", isMaximised);
  if (els.winMax) {
    const label = isMaximised ? "还原" : "最大化";
    els.winMax.setAttribute("aria-label", label);
    els.winMax.title = label;
  }
}

function refreshWindowMaximiseUi() {
  return WailsWindow.IsMaximised().then(syncWindowMaximiseUi).catch(() => {});
}

function toggleWindowMaximise() {
  return WailsWindow.ToggleMaximise().then(refreshWindowMaximiseUi).catch(() => {});
}

function initWindowControls() {
  if (els.winMin) {
    els.winMin.addEventListener("click", () => {
      WailsWindow.Minimise().catch(() => {});
    });
  }
  if (els.winMax) {
    els.winMax.addEventListener("click", () => {
      toggleWindowMaximise();
    });
  }
  if (els.winClose) {
    els.winClose.addEventListener("click", () => {
      // 走 Wails 正常关闭流程，WindowClosing 钩子仍会先抓取窗口状态。
      WailsWindow.Close().catch(() => {});
    });
  }
  if (els.titlebar) {
    els.titlebar.addEventListener("dblclick", (ev) => {
      if (ev.target instanceof Element && ev.target.closest(".window-controls")) return;
      toggleWindowMaximise();
    });
  }
  refreshWindowMaximiseUi();
  Events.On("common:WindowMaximise", () => syncWindowMaximiseUi(true));
  Events.On("common:WindowUnMaximise", () => syncWindowMaximiseUi(false));
  Events.On("common:WindowRestore", () => syncWindowMaximiseUi(false));
  Events.On("common:WindowUnMinimise", () => {
    refreshWindowMaximiseUi();
  });
  window.addEventListener("focus", () => {
    refreshWindowMaximiseUi();
  });
}

function toast(text, isError = false) {
  els.toast.textContent = text;
  els.toast.classList.toggle("error", isError);
  els.toast.classList.remove("hidden");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => els.toast.classList.add("hidden"), 2800);
}

function isActive(s) {
  return ACTIVE_STATES.includes(s);
}

function normalizePair(p) {
  return {
    state: (p && p.state) || "idle",
    message: (p && p.message) || "",
    logs: Array.isArray(p && p.logs) ? p.logs.slice() : [],
  };
}

function sessionOf(st) {
  const s = (st && st.session) || {};
  return {
    state: s.state || "idle",
    deviceId: s.deviceId || "",
    deviceName: s.deviceName || "",
    connection: s.connection || "",
    serial: s.serial || "",
    address: s.address || "",
    message: s.message || "",
  };
}

function sessionInUse(s) {
  return ["connecting", "running", "reconnecting"].includes(s.state);
}

// 后台实际生效的麦克风、剪贴板与文件互传开关均关闭时，前端禁用所有设备的“连接”按钮。
function appliedFeaturesOff(st) {
  if (!st || !st.backendAlive) return false;
  return !st.appliedMicEnabled && !st.appliedClipboardSync && !st.appliedFileTransfer;
}

function setBackendBadge(alive) {
  logsBackendAlive = !!alive;
  els.backendBadge.textContent = "后台已断开";
  els.backendBadge.classList.toggle("offline", !alive);
  els.backendBadge.classList.toggle("hidden", !!alive);
}

function setConnectHelpOpen(open, restoreFocus = false) {
  if (!els.connectHelpBtn || !els.connectHelpPopover) return;
  connectHelpOpen = !!open;
  els.connectHelpPopover.classList.toggle("hidden", !connectHelpOpen);
  els.connectHelpBtn.setAttribute("aria-expanded", connectHelpOpen ? "true" : "false");
  els.connectHelpBtn.classList.toggle("active", connectHelpOpen);
  if (!connectHelpOpen && restoreFocus) els.connectHelpBtn.focus();
}

async function refreshState(silent = false) {
  if (stateRefreshing) {
    stateRefreshQueued = true;
    if (!silent) stateRefreshQueuedSilent = false;
    return stateRefreshPromise || Promise.resolve();
  }
  stateRefreshing = true;
  stateRefreshPromise = (async () => {
    try {
      const st = await UIService.GetState();
      state = st;
      applyTransferDirsFromState(st);
      stateRefreshed = true;
      pairStatus = normalizePair(st.pair);
      if (isActive(pairStatus.state) || pairStatus.state === "need_connect") {
        pairPanelOpen = true;
        connectMode = pairStatus.state === "need_connect" || connectMode;
      }
      setBackendBadge(!!st.backendAlive);
      render();
    } catch (e) {
      if (!silent) toast("读取设置失败：" + errText(e), true);
    } finally {
      stateRefreshing = false;
    }
    // 刷新期间排队的请求必须等它真正完成后才让 await 的调用方继续（例如删除后恢复焦点要等列表重建完）。
    if (stateRefreshQueued) {
      const nextSilent = stateRefreshQueuedSilent;
      stateRefreshQueued = false;
      stateRefreshQueuedSilent = true;
      await refreshState(nextSilent);
    }
  })();
  return stateRefreshPromise;
}

function renderKey() {
  return JSON.stringify({
    state,
    pairStatus,
    pairPanelOpen,
    connectMode,
    featureSaving,
    featureDirty,
    featureError,
    featureDraft,
    featureBaseline,
    connectRequestBusy,
    disconnectBusy,
  });
}

function render() {
  if (!state) return;
  // 轮询结果与本地界面状态都没变化时跳过整页 DOM 重写，避免无意义重绘与焦点/滚动位置抖动。
  const key = renderKey();
  if (key === lastRenderKey) return;
  lastRenderKey = key;
  els.version.textContent = "v" + state.version;
  els.adbWarning.classList.toggle("hidden", !!state.adbReady);
  if (!state.adbReady) {
    els.adbWarning.textContent = "未找到 scrcpy\\adb.exe，无法检测有线设备或执行配对；请确认 scrcpy 目录完整。";
  }
  syncFeatureDraftFromState();
  renderFeatureControls();
  renderSession();
  renderDevices();
  renderPair();
  renderFileTransfer();
  notifyWindowReady();
}

function featureValuesOfState(st) {
  return {
    mic: !!(st && st.micEnabled),
    clip: !!(st && st.clipboardSync),
    file: !!(st && st.fileTransfer),
    tray: !!(st && st.startInTray),
  };
}

function syncFeatureDraftFromState() {
  if (!state || featureDirty) return;
  const base = featureValuesOfState(state);
  featureBaseline = { ...base };
  featureDraft = { ...base };
  els.chkMic.checked = base.mic;
  els.chkClip.checked = base.clip;
  els.chkFile.checked = base.file;
  els.chkTrayOnly.checked = base.tray;
}

function updateFeatureDirty() {
  featureDirty =
    featureDraft.mic !== featureBaseline.mic ||
    featureDraft.clip !== featureBaseline.clip ||
    featureDraft.file !== featureBaseline.file ||
    featureDraft.tray !== featureBaseline.tray;
}

function featureSummary(mic, clip, file) {
  return (
    (mic ? "麦克风开启" : "麦克风关闭") +
    " · " +
    (clip ? "剪贴板同步开启" : "剪贴板同步关闭") +
    " · " +
    (file ? "文件互传开启" : "文件互传关闭")
  );
}

function renderFeatureControls() {
  const disabled = featureSaving;
  els.chkMic.disabled = disabled;
  els.chkClip.disabled = disabled;
  els.chkFile.disabled = disabled;
  els.chkTrayOnly.disabled = disabled;
  els.featureSave.disabled = featureSaving || !featureDirty;
  els.featureSave.textContent = featureSaving ? "保存中…" : "保存";

  let text = "";
  let tone = "muted";
  if (featureSaving) {
    text = "正在保存并应用…";
    tone = "busy";
  } else if (featureError) {
    text = featureError;
    tone = "error";
  } else if (featureDirty) {
    text = "有未保存的更改";
    tone = "dirty";
  } else if (!state || !state.backendAlive) {
    text = "已保存；后台已断开，下次启动 BorrowMic.exe 时按此配置生效。";
    tone = "muted";
  } else {
    const saved = featureValuesOfState(state);
    const applied = {
      mic: !!state.appliedMicEnabled,
      clip: !!state.appliedClipboardSync,
      file: !!state.appliedFileTransfer,
    };
    if (applied.mic !== saved.mic || applied.clip !== saved.clip || applied.file !== saved.file) {
      text = "配置已保存，但后台当前生效：" + featureSummary(applied.mic, applied.clip, applied.file);
      tone = "warn";
    } else {
      text = "后台当前生效：" + featureSummary(applied.mic, applied.clip, applied.file);
      tone = "ok";
    }
  }
  els.featureStatus.textContent = text;
  els.featureStatus.dataset.tone = tone;
}

function renderSession() {
  if (!state) return;
  const s = sessionOf(state);
  const connLabel = s.connection === "usb" ? "有线" : s.connection === "wireless" ? "无线" : "";
  const name = s.deviceName || s.deviceId || "设备";
  let title = "当前未使用设备";
  let detail = s.message || "点击设备行的“连接”开始使用";
  let spinning = false;
  let uiState = s.state;

  if (!state.backendAlive) {
    title = "后台已断开";
    detail = "后台进程已退出，请重新运行 BorrowMic.exe 后再选择设备";
    uiState = "offline";
  } else if (s.state === "running") {
    title = "使用中：" + name + (connLabel ? "（" + connLabel + "）" : "");
    detail = s.serial || s.address || "会话运行中";
    uiState = "running";
  } else if (s.state === "connecting") {
    title = s.message || ("正在连接：" + name);
    detail = s.deviceName ? name + (connLabel ? "（" + connLabel + "）" : "") : "自动寻找已保存设备或等待点击“连接”";
    spinning = true;
    uiState = "connecting";
  } else if (s.state === "reconnecting") {
    title = "等待重连：" + name + (connLabel ? "（" + connLabel + "）" : "");
    detail = s.message || "设备掉线后正在等待自动重连";
    spinning = true;
    uiState = "reconnecting";
  } else if (s.state === "disconnected") {
    title = "已断开所有连接";
    detail = (s.deviceName ? "刚才使用：" + s.deviceName + "；" : "") + "点击设备行的“连接”可重新开始";
    uiState = "disconnected";
  } else if (s.message) {
    detail = s.message;
  }

  els.sessionBar.dataset.state = uiState;
  els.sessionTitle.textContent = title;
  els.sessionDetail.textContent = detail;
  els.sessionSpinner.classList.toggle("hidden", !spinning || !state.backendAlive);
  els.disconnectAll.disabled = disconnectBusy || !state.backendAlive;
  els.disconnectAll.textContent = disconnectBusy ? "断开中…" : "断开所有";
}

function switchTab(tab) {
  if (!els.panels[tab]) return;
  if (tab !== "connect") setConnectHelpOpen(false);
  activeTab = tab;
  for (const btn of els.tabs) {
    const on = btn.dataset.tab === tab;
    btn.classList.toggle("active", on);
    btn.setAttribute("aria-selected", on ? "true" : "false");
  }
  for (const [name, panel] of Object.entries(els.panels)) {
    panel.classList.toggle("hidden", name !== tab);
  }
  if (tab === "connect") {
    startConnectPoll();
    if (state) refreshState(true);
  } else {
    stopConnectPoll();
  }
  if (tab === "logs") {
    startLogs();
  } else {
    stopLogs();
  }
  if (tab === "filetransfer") {
    renderFileTransfer();
    if (state) refreshState(true);
    startTransferTab();
  } else {
    stopTransferTab();
  }
}

// 连接页仅在可见且窗口真正处于前台（拥有焦点）时每 1.5 秒静默刷新一次；切走、失焦、最小化或隐藏即停止，重新可见/聚焦时立即补刷一次。
function isConnectForeground() {
  return activeTab === "connect" && !document.hidden && document.hasFocus();
}

function startConnectPoll() {
  if (!isConnectForeground()) {
    stopConnectPoll();
    return;
  }
  if (!connectTimer) {
    connectTimer = setInterval(() => {
      // 每次触发都复核前台状态，即使漏掉 blur/visibility 事件，失焦后最多再等一个周期也会停掉。
      if (!isConnectForeground()) {
        stopConnectPoll();
        return;
      }
      if (!stateRefreshing) refreshState(true);
    }, CONNECT_POLL_MS);
  }
}

function stopConnectPoll() {
  if (connectTimer) {
    clearInterval(connectTimer);
    connectTimer = 0;
  }
}

function isLogsForeground() {
  return activeTab === "logs" && !document.hidden;
}

function startLogs() {
  if (!isLogsForeground()) {
    stopLogs();
    return;
  }
  if (!logsLoaded) {
    logsLoaded = true;
    els.logsView.replaceChildren();
    logsLastSeq = 0;
    logsInstance = "";
  }
  if (!logsTimer) {
    pollLogs();
    logsTimer = setInterval(pollLogs, LOG_POLL_MS);
  }
}

function stopLogs() {
  if (logsTimer) {
    clearInterval(logsTimer);
    logsTimer = 0;
  }
}

// 文件互传 Tab 仅在可见且窗口处于前台时运行：每 1.5 秒刷新会话/开关，有进行中任务时每 250ms 拉取进度；
// 切走、失焦、最小化或隐藏立即停止，重新进入/聚焦时马上补拉一次。
function isTransferForeground() {
  return activeTab === "filetransfer" && !document.hidden && document.hasFocus();
}

function startTransferTab() {
  if (!isTransferForeground()) {
    stopTransferTab();
    return;
  }
  if (!ftStateTimer) {
    ftStateTimer = setInterval(() => {
      if (!isTransferForeground()) {
        stopTransferTab();
        return;
      }
      if (!stateRefreshing) refreshState(true);
    }, CONNECT_POLL_MS);
  }
  scheduleTransferPoll(0);
}

function stopTransferTab() {
  if (ftStateTimer) {
    clearInterval(ftStateTimer);
    ftStateTimer = 0;
  }
  if (transferPollTimer) {
    clearTimeout(transferPollTimer);
    transferPollTimer = 0;
  }
}

function scheduleTransferPoll(delay) {
  if (transferPollTimer) clearTimeout(transferPollTimer);
  transferPollTimer = 0;
  if (!isTransferForeground()) return;
  transferPollTimer = setTimeout(pollTransferState, delay);
}

function normalizeTransferState(t) {
  const s = t || {};
  const phase = s.phase || "idle";
  return {
    taskId: Number(s.taskId || 0),
    kind: s.kind || "",
    phase,
    serial: s.serial || "",
    currentFile: s.currentFile || "",
    currentPercent: Math.max(0, Math.min(100, Number(s.currentPercent || 0))),
    percent: Math.max(0, Math.min(100, Number(s.percent || 0))),
    bytesDone: Number(s.bytesDone || 0),
    bytesTotal: Number(s.bytesTotal || 0),
    speedBps: Number(s.speedBps || 0),
    elapsedMs: Number(s.elapsedMs || 0),
    summary: s.summary || "",
    error: s.error || "",
  };
}

function isTransferRunning() {
  return transferState.phase === "running";
}

async function pollTransferState() {
  if (!isTransferForeground() || transferPollInFlight) return;
  transferPollInFlight = true;
  try {
    const st = await UIService.GetTransferState();
    if (isTransferForeground() || transferState.phase === "running") {
      const prev = transferState;
      const next = normalizeTransferState(st);
      const changed =
        prev.taskId !== next.taskId ||
        prev.phase !== next.phase ||
        prev.kind !== next.kind ||
        prev.currentFile !== next.currentFile ||
        prev.currentPercent !== next.currentPercent ||
        prev.percent !== next.percent ||
        prev.bytesDone !== next.bytesDone ||
        prev.bytesTotal !== next.bytesTotal ||
        prev.speedBps !== next.speedBps ||
        prev.elapsedMs !== next.elapsedMs ||
        prev.summary !== next.summary ||
        prev.error !== next.error;
      transferState = next;
      if (changed) {
        renderTransferTask();
        renderTransferControls();
      }
    }
  } catch (e) {
    // 桥接异常时保留上一份状态，由上方会话轮询展示“后台已断开”。
  } finally {
    transferPollInFlight = false;
    if (isTransferForeground()) {
      scheduleTransferPoll(isTransferRunning() ? TRANSFER_ACTIVE_POLL_MS : TRANSFER_IDLE_POLL_MS);
    }
  }
}

function appendLogEntries(entries) {
  if (!entries || entries.length === 0) return;
  const list = entries.length > MAX_LOG_LINES ? entries.slice(-MAX_LOG_LINES) : entries;
  const frag = document.createDocumentFragment();
  for (const e of list) {
    const line = document.createElement("div");
    line.className = "log-line kind-" + (e.kind || "info");
    const ts = document.createElement("span");
    ts.className = "log-time";
    ts.textContent = e.time || "";
    const txt = document.createElement("span");
    txt.className = "log-text";
    txt.textContent = e.text || "";
    line.append(ts, txt);
    frag.appendChild(line);
  }
  els.logsView.appendChild(frag);
  while (els.logsView.childElementCount > MAX_LOG_LINES) {
    els.logsView.removeChild(els.logsView.firstElementChild);
  }
  if (els.logsAutoScroll.checked) {
    els.logsView.scrollTop = els.logsView.scrollHeight;
  }
}

async function pollLogs() {
  if (activeTab !== "logs" || document.hidden || logsPolling) return;
  logsPolling = true;
  try {
    const res = await UIService.GetLogs(logsLastSeq);
    setBackendBadge(!!(res && res.backendRunning));
    if (res && res.backendRunning) {
      els.logsStatus.classList.add("hidden");
      els.logsStatus.textContent = "";
      // 后台重启后实例标识会变化，序号从 1 重新开始：清空旧实例日志并从头全量拉取。
      if (res.instance && logsInstance && res.instance !== logsInstance) {
        logsInstance = res.instance;
        logsLastSeq = 0;
        els.logsView.replaceChildren();
        logsPolling = false;
        setTimeout(pollLogs, 0);
        return;
      }
      if (res.instance) logsInstance = res.instance;
      if (res.entries && res.entries.length) {
        appendLogEntries(res.entries);
      }
      if (typeof res.last === "number" && res.last > logsLastSeq) {
        logsLastSeq = res.last;
      }
    } else {
      const msg = (res && res.message) || "后台已断开，请重新运行 BorrowMic.exe 后再查看日志。";
      els.logsStatus.textContent = msg;
      els.logsStatus.classList.remove("hidden");
    }
  } catch (e) {
    setBackendBadge(false);
    els.logsStatus.textContent = "读取后台日志失败：" + errText(e);
    els.logsStatus.classList.remove("hidden");
  } finally {
    logsPolling = false;
  }
}

function formatAddress(d) {
  const parts = [];
  if (d.release) {
    parts.push("Android " + d.release + (d.sdk ? " · SDK " + d.sdk : ""));
  }
  if (d.id) parts.push("序列号 " + d.id);
  return parts.join(" · ") || "设备信息未知";
}

function renderDevices() {
  const devices = (state && state.devices) || [];
  const sess = sessionOf(state);
  const featuresOff = appliedFeaturesOff(state);
  // 轮询结果未变化时跳过 DOM 重建，避免无效重绘和按钮焦点丢失。
  const key = JSON.stringify({
    devices,
    alive: !!(state && state.backendAlive),
    sessionState: sess.state,
    busy: connectRequestBusy,
    disconnecting: disconnectBusy,
    featuresOff,
  });
  if (key === lastDevicesKey) return;
  lastDevicesKey = key;
  els.deviceList.replaceChildren();
  if (devices.length === 0) {
    const empty = document.createElement("div");
    empty.className = "empty-state";
    const icon = document.createElement("div");
    icon.className = "empty-icon";
    icon.textContent = "📱";
    const txt = document.createElement("div");
    const strong = document.createElement("strong");
    strong.textContent = "还没有已保存的手机";
    const p = document.createElement("p");
    p.textContent = "无线手机配对或连接成功后会自动保存在这里；USB 连接只显示当前插着的设备。";
    txt.append(strong, p);
    empty.append(icon, txt);
    els.deviceList.appendChild(empty);
    return;
  }
  for (const d of devices) {
    els.deviceList.appendChild(deviceRow(d));
  }
}

function deviceRow(d) {
  const isUsb = d.connection === "usb";
  const sess = sessionOf(state);
  const connectBusy = sess.state === "connecting";
  const row = document.createElement("div");
  row.className = "device-row" + (isUsb ? " usb" : "") + (d.active ? " active " + sess.state : "");

  const avatar = document.createElement("div");
  avatar.className = "device-avatar";
  avatar.innerHTML = PHONE_SVG;

  const main = document.createElement("div");
  main.className = "device-main";

  const title = document.createElement("div");
  title.className = "device-title";
  const name = document.createElement("span");
  name.className = "device-name";
  name.textContent = d.name || d.model || d.address || "手机";
  title.appendChild(name);

  const connBadge = document.createElement("span");
  connBadge.className = "badge " + (isUsb ? "usb" : "wireless");
  connBadge.textContent = isUsb ? "有线" : "无线";
  title.appendChild(connBadge);

  if (!isUsb && d.default) {
    const def = document.createElement("span");
    def.className = "badge default";
    def.textContent = "默认";
    title.appendChild(def);
  }

  // 已保存无线默认离线，当前后台会话连接的那台标为在线；USB 行仅在线时出现。
  if (d.online) {
    const online = document.createElement("span");
    online.className = "badge online";
    online.textContent = "在线";
    title.appendChild(online);
  } else if (!isUsb) {
    const off = document.createElement("span");
    off.className = "badge offline";
    off.textContent = "离线";
    title.appendChild(off);
  }

  if (d.active) {
    const activeBadge = document.createElement("span");
    let activeText = "使用中";
    if (sess.state === "connecting") activeText = "连接中";
    else if (sess.state === "reconnecting") activeText = "等待重连";
    activeBadge.className = "badge active " + sess.state;
    activeBadge.textContent = activeText;
    title.appendChild(activeBadge);
  }

  const meta = document.createElement("div");
  meta.className = "device-meta";
  meta.textContent = formatAddress(d);

  const sub = document.createElement("div");
  sub.className = "device-sub";
  if (isUsb) {
    sub.textContent = "当前通过 USB 连接（" + d.address + "）· 插上即显示，断开所有后停止使用，拔线后消失";
  } else {
    const pieces = [];
    if (d.address) pieces.push(d.address);
    if (d.lastConnectedAt) pieces.push("最近连接 " + d.lastConnectedAt);
    sub.textContent = pieces.join(" · ") || "暂无连接地址";
  }

  main.append(title, meta, sub);

  const actions = document.createElement("div");
  actions.className = "device-actions";

  const connectBtn = document.createElement("button");
  connectBtn.type = "button";
  connectBtn.className = "btn primary small";
  if (d.active) {
    connectBtn.textContent = sess.state === "connecting" ? "连接中…" : (sess.state === "reconnecting" ? "重连中…" : "使用中");
  } else {
    connectBtn.textContent = "连接";
  }
  const featuresOff = appliedFeaturesOff(state);
  connectBtn.disabled = connectRequestBusy || !state.backendAlive || d.active || connectBusy || featuresOff;
  if (d.active) {
    connectBtn.title = "当前会话正在使用该设备";
  } else if (connectBusy) {
    connectBtn.title = "正在连接其他设备，请稍候";
  } else if (!state.backendAlive) {
    connectBtn.title = "借麦后台已断开";
  } else if (featuresOff) {
    connectBtn.title = "所有功能均已关闭，请先在「功能」页开启至少一项功能并保存";
  } else {
    connectBtn.title = "连接此设备（会自动断开当前会话和其他无线连接）";
  }
  connectBtn.addEventListener("click", () => connectSavedDevice(d));
  actions.appendChild(connectBtn);

  if (!isUsb && d.deletable) {
    if (!d.default) {
      const defBtn = document.createElement("button");
      defBtn.type = "button";
      defBtn.className = "btn ghost small";
      defBtn.textContent = "设为默认";
      defBtn.addEventListener("click", () => setDefaultDevice(d));
      actions.appendChild(defBtn);
    }
    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "btn danger small";
    delBtn.textContent = "删除";
    delBtn.disabled = !!d.active || disconnectBusy;
    if (d.active) delBtn.title = "请先点击“断开所有”按钮后再删除";
    delBtn.addEventListener("click", () => deleteDevice(d));
    actions.appendChild(delBtn);
  }

  row.append(avatar, main, actions);
  return row;
}

async function connectSavedDevice(d) {
  if (connectRequestBusy || !state) return;
  if (!state.backendAlive) {
    toast("后台已断开，请重新运行 BorrowMic.exe", true);
    return;
  }
  if (appliedFeaturesOff(state)) {
    toast("所有功能均已关闭，请先在「功能」页开启至少一项功能并保存", true);
    return;
  }
  connectRequestBusy = true;
  renderSession();
  renderDevices();
  try {
    await UIService.ConnectSavedDevice(
      d.id || "",
      d.name || d.model || d.address || "",
      d.connection || "",
      d.connection === "usb" ? (d.address || "") : "",
      d.address || ""
    );
    toast("正在连接：" + (d.name || d.address));
    const prev = sessionOf(state);
    state.session = {
      state: "connecting",
      deviceId: d.id || "",
      deviceName: d.name || d.model || d.address || "",
      connection: d.connection || "",
      serial: d.connection === "usb" ? (d.address || "") : (prev.deviceId === d.id ? prev.serial : ""),
      address: d.address || "",
      message: "正在连接：" + (d.name || d.address || "设备"),
    };
    state.devices = (state.devices || []).map((x) => ({
      ...x,
      active: x.connection === d.connection && x.id === d.id,
    }));
    lastDevicesKey = "";
    render();
    setTimeout(() => refreshState(true), 150);
  } catch (e) {
    toast("连接失败：" + errText(e), true);
  } finally {
    connectRequestBusy = false;
    if (state) render();
  }
}

async function onDisconnectAll() {
  if (disconnectBusy || !state || !state.backendAlive) return;
  disconnectBusy = true;
  renderSession();
  try {
    await UIService.DisconnectAllDevices();
    toast("正在断开所有连接…");
    const prev = sessionOf(state);
    state.session = {
      state: "disconnected",
      deviceId: prev.deviceId,
      deviceName: prev.deviceName,
      connection: prev.connection,
      serial: prev.serial,
      address: prev.address,
      message: "已断开所有连接",
    };
    state.devices = (state.devices || []).map((x) => ({ ...x, active: false }));
    lastDevicesKey = "";
    render();
    setTimeout(() => refreshState(true), 150);
  } catch (e) {
    toast("断开失败：" + errText(e), true);
  } finally {
    disconnectBusy = false;
    if (state) render();
  }
}

async function setDefaultDevice(d) {
  try {
    await UIService.SetDefaultDevice(d.id);
    toast("已设为默认设备：" + (d.name || d.address));
    await refreshState();
  } catch (e) {
    toast("设置默认失败：" + errText(e), true);
  }
}

function describeDeleteDevice(d) {
  const rawAddress = (d.address || "").trim();
  const id = (d.id || "").trim();
  const address = rawAddress || (id.includes(":") ? id : "");
  const serial = id && id !== address ? id : "";
  const name = (d.name || "").trim();
  const model = (d.model || "").trim() || (name && name !== address && name !== serial ? name : "");
  return {
    model: model || "型号未记录",
    serial: serial ? "序列号 " + serial : "序列号未记录",
    address: address || "暂无连接地址",
    hasModel: !!model,
    hasSerial: !!serial,
  };
}

function restoreDeleteDialogFocus(prev) {
  if (prev && prev.isConnected) {
    prev.focus();
    return;
  }
  if (els.refreshBtn) els.refreshBtn.focus();
}

function closeDeleteDialog(restoreFocus = true) {
  els.deleteBackdrop.classList.add("hidden");
  if (els.app) els.app.inert = false;
  document.removeEventListener("keydown", onDeleteDialogKeydown, true);
  const prev = deleteDialogPrevFocus;
  deleteDialogPrevFocus = null;
  deleteDialogDevice = null;
  deleteDialogBusy = false;
  deleteBackdropArmed = false;
  els.deleteConfirm.disabled = false;
  els.deleteCancel.disabled = false;
  els.deleteConfirm.textContent = "删除设备";
  if (restoreFocus) restoreDeleteDialogFocus(prev);
  return prev;
}

function onDeleteDialogKeydown(ev) {
  if (!deleteDialogDevice) return;
  if (ev.key === "Escape") {
    ev.preventDefault();
    ev.stopPropagation();
    if (!deleteDialogBusy) closeDeleteDialog(true);
    return;
  }
  if (ev.key !== "Tab") return;
  const focusables = [els.deleteCancel, els.deleteConfirm].filter((b) => !b.disabled);
  if (focusables.length === 0) {
    ev.preventDefault();
    return;
  }
  const first = focusables[0];
  const last = focusables[focusables.length - 1];
  const active = document.activeElement;
  if (ev.shiftKey) {
    if (active === first || !els.deleteDialog.contains(active)) {
      ev.preventDefault();
      last.focus();
    }
  } else if (active === last || !els.deleteDialog.contains(active)) {
    ev.preventDefault();
    first.focus();
  }
}

function openDeleteDialog(d) {
  if (!els.deleteBackdrop || deleteDialogDevice) return;
  setConnectHelpOpen(false);
  const info = describeDeleteDevice(d);
  deleteDialogDevice = d;
  deleteDialogBusy = false;
  deleteBackdropArmed = false;
  deleteDialogPrevFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  els.deleteModel.textContent = info.model;
  els.deleteSerial.textContent = info.serial;
  els.deleteAddress.textContent = info.address;
  els.deleteModel.classList.toggle("missing", !info.hasModel);
  els.deleteSerial.classList.toggle("missing", !info.hasSerial);
  els.deleteConfirm.disabled = false;
  els.deleteCancel.disabled = false;
  els.deleteConfirm.textContent = "删除设备";
  els.deleteBackdrop.classList.remove("hidden");
  if (els.app) els.app.inert = true;
  document.addEventListener("keydown", onDeleteDialogKeydown, true);
  els.deleteCancel.focus();
}

async function onConfirmDelete() {
  if (deleteDialogBusy || !deleteDialogDevice) return;
  const d = deleteDialogDevice;
  const label = d.name || d.model || d.address || "手机";
  deleteDialogBusy = true;
  els.deleteConfirm.disabled = true;
  els.deleteCancel.disabled = true;
  els.deleteConfirm.textContent = "正在删除…";
  try {
    await UIService.DeleteDevice(d.id);
  } catch (e) {
    if (!deleteDialogDevice) return;
    deleteDialogBusy = false;
    els.deleteConfirm.disabled = false;
    els.deleteCancel.disabled = false;
    els.deleteConfirm.textContent = "删除设备";
    els.deleteCancel.focus();
    toast("删除失败：" + errText(e), true);
    return;
  }
  const prev = closeDeleteDialog(false);
  toast("已删除：" + label);
  await refreshState();
  restoreDeleteDialogFocus(prev);
}

function deleteDevice(d) {
  openDeleteDialog(d);
}

function renderPair() {
  const p = pairStatus;
  const active = isActive(p.state);
  els.pairPanel.classList.toggle("hidden", !pairPanelOpen);
  els.pairToggle.textContent = pairPanelOpen ? "收起配对" : "＋ 配对新手机";

  if (state && state.lanHint) {
    const last = state.lanHint.split(".").pop();
    els.pairLanHint.textContent =
      "本机内网 IP：" + state.lanHint + (state.lanAlias ? "（" + state.lanAlias + "）" : "") +
      "；地址可只填最后一段，如 " + last + " 37000";
  } else {
    els.pairLanHint.textContent = "未自动识别到本机内网 IP，请填写完整 IP 和端口（空格分隔）。";
  }

  els.pairStart.disabled = active;
  els.pairCancel.classList.toggle("hidden", !active || connectMode);

  const showStatus = p.state !== "idle" && p.state !== "";
  els.pairStatus.classList.toggle("hidden", !showStatus);
  els.pairStatus.dataset.state = p.state;
  els.pairMessage.textContent = p.message || "";
  els.pairSpinner.classList.toggle("hidden", !active || connectMode);
  els.pairLogs.textContent = (p.logs || []).join("\n");
  if (p.logs && p.logs.length) {
    els.pairLogs.scrollTop = els.pairLogs.scrollHeight;
  }

  const needConnect = connectMode || p.state === "need_connect";
  els.connectForm.classList.toggle("hidden", !needConnect);
  els.connectStart.disabled = active;
  els.connectCancel.classList.toggle("hidden", !(active && connectMode));
}

function showPairError(el, msg) {
  if (!msg) {
    el.classList.add("hidden");
    el.textContent = "";
    return;
  }
  el.textContent = msg;
  el.classList.remove("hidden");
}

async function onStartPair(e) {
  e.preventDefault();
  showPairError(els.pairFormError, "");
  showPairError(els.connectFormError, "");
  const addr = els.pairAddr.value.trim();
  const code = els.pairCode.value.trim();
  if (!addr) {
    showPairError(els.pairFormError, "请填写手机弹窗显示的配对地址（IP 和端口）。");
    els.pairAddr.focus();
    return;
  }
  if (!/^\d{6}$/.test(code)) {
    showPairError(els.pairFormError, "配对码应为手机弹窗显示的 6 位数字。");
    els.pairCode.focus();
    return;
  }
  connectMode = false;
  try {
    await UIService.StartPair(addr, code);
    if (["idle", "connected", "cancelled", "failed"].includes(pairStatus.state)) {
      pairStatus = { state: "pairing", message: "正在配对：" + addr + " ...", logs: [] };
      renderPair();
    }
  } catch (err) {
    showPairError(els.pairFormError, errText(err));
  }
}

async function onConnectDevice(e) {
  e.preventDefault();
  showPairError(els.connectFormError, "");
  const addr = els.connectAddr.value.trim();
  if (!addr) {
    showPairError(els.connectFormError, "请填写手机“无线调试”主页上显示的 IP 和端口。");
    els.connectAddr.focus();
    return;
  }
  try {
    await UIService.ConnectDevice(addr);
    if (pairStatus.state === "need_connect") {
      pairStatus = { ...pairStatus, state: "connecting", message: "正在连接：" + addr + " ..." };
      renderPair();
    }
  } catch (err) {
    showPairError(els.connectFormError, errText(err));
  }
}

async function onCancelPair() {
  try {
    await UIService.CancelPair();
  } catch (e) {
    toast("取消失败：" + errText(e), true);
  }
}

function onFeatureDraftChange() {
  if (featureSaving || !state) return;
  featureDraft = {
    mic: els.chkMic.checked,
    clip: els.chkClip.checked,
    file: els.chkFile.checked,
    tray: els.chkTrayOnly.checked,
  };
  featureError = "";
  updateFeatureDirty();
  renderFeatureControls();
}

async function onSaveFeatures() {
  if (featureSaving || !state || !featureDirty) return;
  featureSaving = true;
  featureError = "";
  const mic = els.chkMic.checked;
  const clip = els.chkClip.checked;
  const file = els.chkFile.checked;
  const tray = els.chkTrayOnly.checked;
  const hadBackend = !!state.backendAlive;
  const trayChanged = tray !== !!state.startInTray;
  const prevFile = !!state.fileTransfer;
  renderFeatureControls();
  try {
    await UIService.SaveFeatures(mic, clip, file, tray);
    featureDraft = { mic, clip, file, tray };
    featureBaseline = { mic, clip, file, tray };
    state.micEnabled = mic;
    state.clipboardSync = clip;
    state.fileTransfer = file;
    state.startInTray = tray;
    if (hadBackend) {
      state.appliedMicEnabled = mic;
      state.appliedClipboardSync = clip;
      state.appliedFileTransfer = file;
    }
    featureDirty = false;
    if (prevFile && !file && transferState.phase === "running") {
      toast("已关闭文件互传，正在取消传输任务");
    }
    let msg = hadBackend ? "功能设置已保存并生效" : "已保存，下次启动借麦时生效";
    if (hadBackend && trayChanged) msg += "（启动方式下次启动生效）";
    toast(msg);
    setTimeout(() => refreshState(true), 120);
  } catch (e) {
    const text = errText(e);
    featureError = text.includes("配置已保存") ? text : "保存失败：" + text;
    toast(featureError, true);
    // 配置可能已落盘但后台热应用失败：刷新后台实际生效字段，但不覆盖当前草稿。
    setTimeout(() => refreshState(true), 120);
  } finally {
    featureSaving = false;
    renderFeatureControls();
  }
}

function fileFeatureActive() {
  return !!(state && state.backendAlive && state.fileTransfer && state.appliedFileTransfer);
}

function requireFileFeatureActive() {
  if (fileFeatureActive()) return true;
  toast("文件互传未开启或尚未在后台生效，请先到「功能」页开启并保存", true);
  return false;
}

function sessionRunning() {
  return !!(state && state.backendAlive && sessionOf(state).state === "running");
}

function formatBytes(n) {
  const v = Number(n || 0);
  if (!isFinite(v) || v <= 0) return "0 B";
  if (v < 1024) return Math.round(v) + " B";
  const units = ["KB", "MB", "GB", "TB"];
  let x = v / 1024;
  let i = 0;
  while (x >= 1024 && i < units.length - 1) {
    x /= 1024;
    i++;
  }
  return (x >= 100 ? x.toFixed(0) : x.toFixed(1)) + " " + units[i];
}

function formatSpeed(bps) {
  const v = Number(bps || 0);
  if (!isFinite(v) || v <= 0) return "";
  return formatBytes(v) + "/s";
}

function formatElapsed(ms) {
  const total = Math.max(0, Math.round(Number(ms || 0) / 1000));
  if (total < 60) return (Number(ms || 0) / 1000).toFixed(1) + " 秒";
  const m = Math.floor(total / 60);
  const s = total % 60;
  return m + " 分 " + s + " 秒";
}

function mergePushPaths(base, incoming) {
  const seen = new Set((base || []).map((p) => String(p).toLowerCase()));
  const out = (base || []).slice();
  for (const raw of incoming || []) {
    const p = String(raw || "").trim();
    if (!p) continue;
    const key = p.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(p);
  }
  return out;
}

function mergePullPaths(base, incoming) {
  const seen = new Set(base || []);
  const out = (base || []).slice();
  for (const raw of incoming || []) {
    const p = String(raw || "").trim();
    if (!p || seen.has(p)) continue;
    seen.add(p);
    out.push(p);
  }
  return out;
}

function newFtTreeState() {
  return { expanded: new Set(), loading: new Set(), errors: new Map(), cache: new Map() };
}

function ftKindKey(side, p) {
  return side === "push" ? String(p).toLowerCase() : String(p);
}

function ftTreeKey(side, p) {
  return side === "push" ? String(p).toLowerCase() : String(p);
}

function ftRoots(side) {
  return side === "push" ? ftPushPaths : ftPullPaths;
}

function ftKinds(side) {
  return side === "push" ? ftPushKinds : ftPullKinds;
}

function ftTreeState(side) {
  return side === "push" ? ftPushTree : ftPullTree;
}

function isWindowsDriveRoot(p) {
  return /^[A-Za-z]:[\\/]?$/.test(String(p || ""));
}

function pathParentDir(p) {
  let s = String(p || "");
  if (!s) return "";
  if (/^[A-Za-z]:[\\/]?$/.test(s)) return s.slice(0, 2) + "\\";
  s = s.replace(/[\\/]+$/, "");
  if (/^[A-Za-z]:$/.test(s)) return s + "\\";
  const i = Math.max(s.lastIndexOf("\\"), s.lastIndexOf("/"));
  if (i < 0) return "";
  if (i === 0) return s.slice(0, 1);
  const parent = s.slice(0, i);
  if (/^[A-Za-z]:$/.test(parent)) return parent + "\\";
  return parent || "";
}

async function resolvePushPathKinds(paths) {
  const kinds = new Map();
  const unresolved = [];
  const pending = new Map();
  for (const raw of paths || []) {
    const p = String(raw || "").trim();
    if (!p) continue;
    const key = ftKindKey("push", p);
    if (ftPushKinds.has(key)) {
      kinds.set(key, ftPushKinds.get(key));
      continue;
    }
    if (isWindowsDriveRoot(p) || /[\\/]$/.test(p)) {
      kinds.set(key, true);
      continue;
    }
    const parent = pathParentDir(p);
    if (!parent) {
      unresolved.push(p);
      continue;
    }
    if (!pending.has(parent)) pending.set(parent, []);
    pending.get(parent).push(p);
  }
  await Promise.all(
    Array.from(pending.entries()).map(async ([parent, list]) => {
      let entryMap = null;
      try {
        const res = await UIService.ListLocalDir(parent);
        entryMap = new Map();
        const entries = res && Array.isArray(res.entries) ? res.entries : [];
        for (const e of entries) {
          if (e && typeof e.path === "string") entryMap.set(ftKindKey("push", e.path), !!e.isDir);
        }
      } catch (e) {
        entryMap = null;
      }
      if (!entryMap) {
        unresolved.push(...list);
        return;
      }
      for (const p of list) {
        const k = ftKindKey("push", p);
        if (entryMap.has(k)) kinds.set(k, entryMap.get(k));
        else unresolved.push(p);
      }
    })
  );
  const direct = unresolved.slice(0, 64);
  await Promise.all(
    direct.map(async (p) => {
      const k = ftKindKey("push", p);
      if (kinds.has(k)) return;
      try {
        await UIService.ListLocalDir(p);
        kinds.set(k, true);
      } catch (e) {
        kinds.set(k, false);
      }
    })
  );
  for (const p of unresolved.slice(64)) {
    const k = ftKindKey("push", p);
    if (!kinds.has(k)) kinds.set(k, false);
  }
  return kinds;
}

// ---------- 固定高度虚拟滚动列表 ----------
// 只渲染可视窗口及上下缓冲行，1000+ 项时 DOM 仍保持约 20 行；滚动时用上下占位高度维持总滚动范围。
const virtualListStates = new WeakMap();

function updateVirtualList(container, items, renderRow, opts) {
  if (!container) return;
  let st = virtualListStates.get(container);
  if (!st) {
    st = { items: [], renderRow: null, opts: {}, lastStart: -1, lastEnd: -1 };
    virtualListStates.set(container, st);
    // 滚动时直接按可视范围重绘；范围未变化时 paintVirtualList 会立即返回，开销仅是一次比较。
    container.addEventListener("scroll", () => paintVirtualList(container, false), { passive: true });
  }
  st.items = Array.isArray(items) ? items : [];
  st.renderRow = renderRow;
  st.opts = opts || {};
  st.lastStart = -1;
  st.lastEnd = -1;
  paintVirtualList(container, true);
}

function paintVirtualList(container, force) {
  const st = virtualListStates.get(container);
  if (!st) return;
  const rowH = Number(st.opts.rowHeight) || FT_VROW_H;
  const total = st.items.length;
  if (!total) {
    st.lastStart = -1;
    st.lastEnd = -1;
    container.replaceChildren();
    container.scrollTop = 0;
    const text = st.opts.emptyText || "";
    if (text) {
      const empty = document.createElement("div");
      empty.className = st.opts.emptyClass || "ft-path-empty";
      empty.textContent = text;
      container.appendChild(empty);
    }
    return;
  }
  const fallbackH = Number(st.opts.fallbackHeight) || 260;
  // 空列表或短列表时容器会先按内容收缩，若只读当前 clientHeight 会少渲染可视行；至少按最大高度计算窗口。
  const viewH = Math.max(container.clientHeight || 0, fallbackH);
  // 列表缩短（清空、折叠、移除根项）后若旧滚动位置超出新内容高度，先夹回有效范围再计算窗口。
  const maxScroll = Math.max(0, total * rowH - viewH);
  if (container.scrollTop > maxScroll) container.scrollTop = maxScroll;
  const scrollTop = container.scrollTop;
  const start = Math.max(0, Math.floor(scrollTop / rowH) - VIRTUAL_BUFFER_ROWS);
  const end = Math.min(total, Math.ceil((scrollTop + viewH) / rowH) + VIRTUAL_BUFFER_ROWS);
  if (!force && start === st.lastStart && end === st.lastEnd) return;
  const frag = document.createDocumentFragment();
  const top = document.createElement("div");
  top.className = "ft-vspacer";
  top.style.height = start * rowH + "px";
  frag.appendChild(top);
  for (let i = start; i < end; i++) {
    const row = st.renderRow ? st.renderRow(st.items[i], i) : null;
    if (!row) continue;
    row.style.height = rowH + "px";
    row.style.boxSizing = "border-box";
    frag.appendChild(row);
  }
  const bottom = document.createElement("div");
  bottom.className = "ft-vspacer";
  bottom.style.height = (total - end) * rowH + "px";
  frag.appendChild(bottom);
  container.replaceChildren(frag);
  st.lastStart = start;
  st.lastEnd = end;
}

// ---------- 推送/拉取选择列表：可展开目录树 + 虚拟滚动 ----------

function resetFtSelection(side) {
  if (side === "push") {
    ftPushPaths = [];
    ftPushKinds = new Map();
    ftPushTree = newFtTreeState();
  } else {
    ftPullPaths = [];
    ftPullKinds = new Map();
    ftPullTree = newFtTreeState();
  }
}

function keyUnderRoot(key, rootKey) {
  if (key === rootKey) return true;
  if (!key.startsWith(rootKey)) return false;
  if (rootKey.endsWith("\\") || rootKey.endsWith("/")) return true;
  const ch = key.charAt(rootKey.length);
  return ch === "\\" || ch === "/";
}

function pruneFtTreeForRoot(side, rootPath) {
  const tree = ftTreeState(side);
  const rootKey = ftTreeKey(side, rootPath);
  for (const set of [tree.expanded, tree.loading]) {
    for (const key of Array.from(set)) {
      if (keyUnderRoot(key, rootKey)) set.delete(key);
    }
  }
  for (const map of [tree.errors, tree.cache]) {
    for (const key of Array.from(map.keys())) {
      if (keyUnderRoot(key, rootKey)) map.delete(key);
    }
  }
}

function removeFtRoot(side, path) {
  if (!fileFeatureActive()) return;
  if (side === "push") {
    ftPushPaths = ftPushPaths.filter((x) => x !== path);
    ftPushKinds.delete(ftKindKey(side, path));
  } else {
    ftPullPaths = ftPullPaths.filter((x) => x !== path);
    ftPullKinds.delete(ftKindKey(side, path));
  }
  pruneFtTreeForRoot(side, path);
  renderSelection(side);
  renderTransferControls();
}

function flattenSelection(side) {
  const roots = ftRoots(side);
  const kinds = ftKinds(side);
  const tree = ftTreeState(side);
  const rows = [];
  for (const root of roots) {
    const key = ftTreeKey(side, root);
    const isDir = kinds.get(ftKindKey(side, root)) === true;
    const entries = tree.cache.get(key);
    rows.push({
      type: isDir ? "dir" : "file",
      isRoot: true,
      path: root,
      displayText: root,
      isDir,
      depth: 0,
      expanded: isDir && tree.expanded.has(key),
      countText: isDir && entries ? entries.length + " 项" : "",
    });
    if (isDir && tree.expanded.has(key)) appendExpandedTreeRows(side, tree, root, 1, rows);
  }
  return rows;
}

function appendExpandedTreeRows(side, tree, dirPath, depth, rows) {
  if (depth > 64) return;
  const key = ftTreeKey(side, dirPath);
  if (tree.loading.has(key)) {
    rows.push({ type: "status", depth, text: "正在读取目录…" });
    return;
  }
  if (tree.errors.has(key)) {
    rows.push({ type: "error", depth, path: dirPath, text: "读取失败：" + tree.errors.get(key) });
    return;
  }
  const entries = tree.cache.get(key);
  if (!entries) {
    rows.push({ type: "status", depth, text: "正在读取目录…" });
    return;
  }
  if (!entries.length) {
    rows.push({ type: "status", depth, text: "此目录为空" });
    return;
  }
  for (const e of entries) {
    const eKey = ftTreeKey(side, e.path);
    const isDir = !!e.isDir;
    const expanded = isDir && tree.expanded.has(eKey);
    const cached = isDir ? tree.cache.get(eKey) : null;
    rows.push({
      type: isDir ? "dir" : "file",
      isRoot: false,
      path: e.path,
      displayText: e.name,
      isDir,
      depth,
      expanded,
      countText: isDir && cached ? cached.length + " 项" : "",
    });
    if (isDir && expanded) appendExpandedTreeRows(side, tree, e.path, depth + 1, rows);
  }
}

function renderSelectionRow(side, row) {
  const controlsDisabled = !fileFeatureActive();
  const el = document.createElement("div");
  el.className = "ft-path-item ft-path-row" + (row.isRoot ? " root" : " child");
  el.style.paddingLeft = 6 + Math.min(row.depth, 12) * 16 + "px";
  if (row.type === "status") {
    el.classList.add("ft-path-status");
    const text = document.createElement("span");
    text.className = "ft-path-text";
    text.textContent = row.text;
    el.appendChild(text);
    return el;
  }
  if (row.type === "error") {
    el.classList.add("ft-path-status", "error");
    const text = document.createElement("span");
    text.className = "ft-path-text";
    text.textContent = row.text;
    text.title = row.text;
    const retry = document.createElement("button");
    retry.type = "button";
    retry.className = "ft-tree-retry";
    retry.textContent = "重试";
    retry.disabled = controlsDisabled;
    retry.addEventListener("click", (ev) => {
      ev.stopPropagation();
      retryFtDir(side, row.path);
    });
    el.append(text, retry);
    return el;
  }
  if (row.type === "dir") {
    const main = document.createElement("button");
    main.type = "button";
    main.className = "ft-tree-main";
    main.title = row.path;
    main.disabled = controlsDisabled;
    main.setAttribute("aria-expanded", row.expanded ? "true" : "false");
    const arrow = document.createElement("span");
    arrow.className = "ft-tree-arrow";
    arrow.setAttribute("aria-hidden", "true");
    arrow.textContent = row.expanded ? "▾" : "▸";
    const icon = document.createElement("span");
    icon.className = "ft-tree-icon";
    icon.setAttribute("aria-hidden", "true");
    icon.textContent = "📁";
    const name = document.createElement("span");
    name.className = "ft-path-text";
    name.textContent = row.displayText;
    main.append(arrow, icon, name);
    if (row.countText) {
      const count = document.createElement("span");
      count.className = "ft-tree-count";
      count.textContent = row.countText;
      main.appendChild(count);
    }
    main.addEventListener("click", (ev) => {
      ev.stopPropagation();
      toggleFtDir(side, row.path);
    });
    el.appendChild(main);
  } else {
    const wrap = document.createElement("span");
    wrap.className = "ft-tree-file";
    wrap.title = row.path;
    const spacer = document.createElement("span");
    spacer.className = "ft-tree-arrow ft-tree-arrow-spacer";
    spacer.setAttribute("aria-hidden", "true");
    const icon = document.createElement("span");
    icon.className = "ft-tree-icon";
    icon.setAttribute("aria-hidden", "true");
    icon.textContent = "📄";
    const name = document.createElement("span");
    name.className = "ft-path-text";
    name.textContent = row.displayText;
    wrap.append(spacer, icon, name);
    el.appendChild(wrap);
  }
  if (row.isRoot) {
    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "ft-path-remove";
    remove.setAttribute("aria-label", "移除 " + row.path);
    remove.title = "移除";
    remove.textContent = "×";
    remove.disabled = controlsDisabled;
    remove.addEventListener("click", (ev) => {
      ev.stopPropagation();
      removeFtRoot(side, row.path);
    });
    el.appendChild(remove);
  }
  return el;
}

async function loadFtDir(side, dirPath) {
  if (!fileFeatureActive()) return;
  const tree = ftTreeState(side);
  const key = ftTreeKey(side, dirPath);
  if (tree.loading.has(key) || tree.cache.has(key)) return;
  tree.loading.add(key);
  tree.errors.delete(key);
  renderSelection(side);
  try {
    const res = side === "push" ? await UIService.ListLocalDir(dirPath) : await UIService.ListPhoneDir(dirPath);
    if (ftTreeState(side) !== tree) return;
    const entries = [];
    if (res && Array.isArray(res.entries)) {
      for (const e of res.entries) {
        if (!e || typeof e.path !== "string" || !e.path) continue;
        entries.push({ name: String(e.name || ""), path: e.path, isDir: !!e.isDir });
      }
    }
    tree.cache.set(key, entries);
  } catch (e) {
    if (ftTreeState(side) !== tree) return;
    tree.errors.set(key, errText(e));
  }
  if (ftTreeState(side) !== tree) return;
  tree.loading.delete(key);
  renderSelection(side);
}

async function toggleFtDir(side, dirPath) {
  if (!fileFeatureActive()) return;
  const tree = ftTreeState(side);
  const key = ftTreeKey(side, dirPath);
  if (tree.loading.has(key)) return;
  if (tree.expanded.has(key)) {
    tree.expanded.delete(key);
    renderSelection(side);
    return;
  }
  tree.expanded.add(key);
  if (tree.cache.has(key)) {
    tree.errors.delete(key);
    renderSelection(side);
    return;
  }
  await loadFtDir(side, dirPath);
}

function retryFtDir(side, dirPath) {
  if (!fileFeatureActive()) return;
  const tree = ftTreeState(side);
  const key = ftTreeKey(side, dirPath);
  if (tree.loading.has(key)) return;
  tree.errors.delete(key);
  loadFtDir(side, dirPath);
}

function renderSelection(side) {
  if (side === "push") renderPushSelection();
  else renderPullSelection();
}

function selectionCount(side) {
  return ftRoots(side).length;
}

function renderPushSelection() {
  const count = selectionCount("push");
  els.ftPushCount.textContent = count ? "已选 " + count + " 项" : "";
  els.ftPushCount.classList.toggle("hidden", !count);
  const rows = flattenSelection("push");
  updateVirtualList(els.ftPushList, rows, (row) => renderSelectionRow("push", row), {
    rowHeight: FT_VROW_H,
    emptyText: "尚未选择文件或目录",
    emptyClass: "ft-path-empty",
    fallbackHeight: 260,
  });
}

function renderPullSelection() {
  const count = selectionCount("pull");
  els.ftPullCount.textContent = count ? "已选 " + count + " 项" : "";
  els.ftPullCount.classList.toggle("hidden", !count);
  const rows = flattenSelection("pull");
  updateVirtualList(els.ftPullList, rows, (row) => renderSelectionRow("pull", row), {
    rowHeight: FT_VROW_H,
    emptyText: "尚未选择手机文件或目录",
    emptyClass: "ft-path-empty",
    fallbackHeight: 260,
  });
}

function renderTransferControls() {
  if (!state) return;
  let banner = "";
  let tone = "warning";
  if (!state.backendAlive) {
    banner = "后台已断开，请重新启动 BorrowMic.exe；后台断开后传输任务不会继续。";
  } else if (!state.fileTransfer) {
    banner = "文件互传已关闭。请先到「功能」页开启「文件互传」并保存。";
  } else if (!state.appliedFileTransfer) {
    banner = "配置已保存，但文件互传尚未在后台生效；请到「功能」页重新保存，或稍候重试。";
  } else if (!sessionRunning()) {
    banner = "请先在「连接」页连接手机并等待会话处于“使用中”；不建议一次传输大量文件：传输使用 adb，不支持断点续传。";
    tone = "info";
  } else {
    banner = "不建议一次传输大量文件：传输使用 adb，不支持断点续传。";
    tone = "info";
  }
  els.ftBanner.textContent = banner;
  els.ftBanner.classList.toggle("hidden", !banner);
  els.ftBanner.classList.toggle("warning", tone === "warning");
  els.ftBanner.classList.toggle("info", tone !== "warning");

  const canUse = fileFeatureActive();
  const canBrowsePhone = canUse && sessionRunning();
  const running = isTransferRunning();
  const busy = ftRequestBusy || running;

  els.ftPushRemoteDir.textContent = ftPushRemoteDir || FT_DEFAULT_REMOTE_DIR;
  for (const btn of els.ftQuickButtons) {
    btn.classList.toggle("active", btn.dataset.ftQuick === ftPushRemoteDir);
    btn.disabled = !canUse;
  }
  els.ftPullLocalDir.textContent = ftPullLocalDir || "尚未选择电脑存放目录";

  const pickDisabled = !canUse || ftRequestBusy;
  const dropDisabled = pickDisabled;
  els.ftPushBrowse.disabled = !canBrowsePhone || phoneDir !== null;
  els.ftPullPickPhone.disabled = !canBrowsePhone || phoneDir !== null;
  els.ftPullPickFolder.disabled = pickDisabled;
  els.ftPushPickFiles.disabled = pickDisabled;
  els.ftPushPickFolder.disabled = pickDisabled;
  els.ftPushClear.disabled = !canUse;
  els.ftPullClear.disabled = !canUse;
  els.ftPushDrop.classList.toggle("disabled", dropDisabled);
  els.ftPushDrop.setAttribute("aria-disabled", dropDisabled ? "true" : "false");
  els.ftPushDrop.tabIndex = dropDisabled ? -1 : 0;
  els.ftPushDrop.title = !canUse ? "文件互传未开启或后台尚未生效" : "";
  els.ftPushList.classList.toggle("disabled", !canUse);
  els.ftPullList.classList.toggle("disabled", !canUse);

  els.ftPushStart.disabled = !canUse || !sessionRunning() || !ftPushPaths.length || busy;
  els.ftPullStart.disabled = !canUse || !sessionRunning() || !ftPullPaths.length || !ftPullLocalDir || busy;
  els.ftPushStart.title = running
    ? "当前已有传输任务，请等待完成或先取消"
    : !canUse
      ? "文件互传未开启或后台尚未生效"
      : !sessionRunning()
        ? "请先连接手机并等待会话运行中"
        : "";
  els.ftPullStart.title = els.ftPushStart.title;

  els.ftCancel.disabled = ftRequestBusy || !state.backendAlive;
}

function renderTransferTask() {
  const t = transferState;
  const phase = t.phase || "idle";
  const labels = { idle: "空闲", running: "传输中", success: "已完成", failed: "失败", cancelled: "已取消" };
  els.ftTaskBadge.textContent = labels[phase] || phase;
  els.ftTaskBadge.className = "ft-task-badge " + phase;
  if (phase === "idle") {
    els.ftTaskEmpty.classList.remove("hidden");
    els.ftTaskBody.classList.add("hidden");
    return;
  }
  els.ftTaskEmpty.classList.add("hidden");
  els.ftTaskBody.classList.remove("hidden");

  const kindText = t.kind === "push" ? "推送（电脑 → 手机）" : t.kind === "pull" ? "拉取（手机 → 电脑）" : "文件传输";
  els.ftTaskKind.textContent = kindText;
  const statusText = {
    running: "正在传输…",
    success: "传输完成",
    failed: "传输失败",
    cancelled: "传输已取消",
  };
  els.ftTaskStatus.textContent = statusText[phase] || phase;

  let barPct = 0;
  let indeterminate = false;
  if (phase === "running") {
    if (t.kind === "push" && t.percent > 0) barPct = t.percent;
    else if (t.currentPercent > 0) barPct = t.currentPercent;
    else indeterminate = true;
  } else if (phase === "success") {
    barPct = 100;
  } else {
    barPct = t.kind === "push" && t.percent > 0 ? t.percent : t.currentPercent || t.percent;
  }
  els.ftProgress.classList.toggle("indeterminate", indeterminate);
  els.ftProgressFill.style.width = indeterminate ? "35%" : Math.max(0, Math.min(100, barPct)) + "%";

  if (phase === "running") {
    if (t.kind === "push" && t.percent > 0) els.ftTaskPercent.textContent = t.percent + "%";
    else if (t.currentPercent > 0) els.ftTaskPercent.textContent = "当前文件 " + t.currentPercent + "%";
    else els.ftTaskPercent.textContent = "传输中…";
  } else if (phase === "success") {
    els.ftTaskPercent.textContent = "100%";
  } else {
    els.ftTaskPercent.textContent = barPct > 0 ? Math.round(barPct) + "%" : "";
  }
  els.ftTaskCurrent.textContent =
    phase === "running"
      ? t.currentFile
        ? "当前：" + t.currentFile
        : "准备中…"
      : t.currentFile
        ? "最后文件：" + t.currentFile
        : "";

  let bytesText = "";
  if (t.bytesTotal > 0) bytesText = "已传 " + formatBytes(t.bytesDone) + " / " + formatBytes(t.bytesTotal);
  else if (t.bytesDone > 0) bytesText = "已传 " + formatBytes(t.bytesDone);
  els.ftTaskBytes.textContent = bytesText;

  const speed = formatSpeed(t.speedBps);
  if (phase === "running") {
    els.ftTaskSpeed.textContent = speed ? "速度 " + speed : "速度测量中…";
  } else {
    els.ftTaskSpeed.textContent = speed ? "平均速度 " + speed : "";
  }
  els.ftTaskElapsed.textContent = t.elapsedMs > 0 ? "耗时 " + formatElapsed(t.elapsedMs) : "";

  if (phase === "success") {
    els.ftTaskSummary.textContent = t.summary || "传输完成";
    els.ftTaskSummary.classList.remove("hidden");
  } else if (phase === "cancelled") {
    els.ftTaskSummary.textContent = t.summary || "已取消传输";
    els.ftTaskSummary.classList.remove("hidden");
  } else {
    els.ftTaskSummary.textContent = "";
    els.ftTaskSummary.classList.add("hidden");
  }
  if (phase === "failed") {
    els.ftTaskError.textContent = "失败原因：" + (t.error || "未知错误");
    els.ftTaskError.classList.remove("hidden");
  } else {
    els.ftTaskError.textContent = "";
    els.ftTaskError.classList.add("hidden");
  }
  els.ftCancel.classList.toggle("hidden", phase !== "running");
  els.ftCancel.disabled = ftRequestBusy || !state || !state.backendAlive;
}

function renderFileTransfer() {
  if (!state) return;
  renderPushSelection();
  renderPullSelection();
  renderTransferControls();
  renderTransferTask();
}

// 从后端配置恢复上次使用的手机接收目录与电脑存放目录；用户已在本页手动改过时不被轮询结果覆盖。
function applyTransferDirsFromState(st) {
  if (!st) return;
  const pushDir = String(st.pushRemoteDir || "").trim();
  if (!ftPushRemoteDirTouched && pushDir) ftPushRemoteDir = pushDir;
  const pullDir = String(st.pullLocalDir || "").trim();
  if (!ftPullLocalDirTouched && pullDir) ftPullLocalDir = pullDir;
}

async function persistPushRemoteDir(dir) {
  try {
    await UIService.SavePushRemoteDir(dir);
  } catch (e) {
    toast("记住手机接收目录失败：" + errText(e), true);
  }
}

async function persistPullLocalDir(dir) {
  try {
    await UIService.SavePullLocalDir(dir);
  } catch (e) {
    toast("记住电脑存放目录失败：" + errText(e), true);
  }
}

function setPushRemoteDir(dir) {
  const value = String(dir || "").trim() || FT_DEFAULT_REMOTE_DIR;
  ftPushRemoteDir = value;
  ftPushRemoteDirTouched = true;
  renderTransferControls();
  void persistPushRemoteDir(value);
}

function setPullLocalDir(dir) {
  const value = String(dir || "").trim();
  if (!value) return;
  ftPullLocalDir = value;
  ftPullLocalDirTouched = true;
  renderTransferControls();
  void persistPullLocalDir(value);
}

async function initFileTransferDefaults() {
  if (ftLocalDirInitialized) return;
  ftLocalDirInitialized = true;
  try {
    const dir = await UIService.GetDefaultDownloadDir();
    if (dir && !ftPullLocalDirTouched && !ftPullLocalDir) {
      ftPullLocalDir = String(dir);
      renderTransferControls();
    }
  } catch (e) {
    // 拿不到默认下载目录时保留为空，用户可手动点击“更改…”选择。
  }
}

function addPushPaths(paths, kindsByKey) {
  if (!requireFileFeatureActive()) return;
  if (kindsByKey instanceof Map) {
    for (const [key, isDir] of kindsByKey.entries()) ftPushKinds.set(key, !!isDir);
  }
  const before = ftPushPaths.length;
  ftPushPaths = mergePushPaths(ftPushPaths, paths);
  for (const p of ftPushPaths) {
    const key = ftKindKey("push", p);
    if (!ftPushKinds.has(key)) ftPushKinds.set(key, false);
  }
  renderPushSelection();
  renderTransferControls();
  const added = ftPushPaths.length - before;
  if (added > 0) toast("已添加 " + added + " 项到推送列表");
  else if (paths && paths.length) toast("所选项目已在推送列表中");
}

function addPullPaths(paths, kindsByKey) {
  if (!requireFileFeatureActive()) return;
  if (kindsByKey instanceof Map) {
    for (const [key, isDir] of kindsByKey.entries()) ftPullKinds.set(key, !!isDir);
  }
  const before = ftPullPaths.length;
  ftPullPaths = mergePullPaths(ftPullPaths, paths);
  for (const p of ftPullPaths) {
    const key = ftKindKey("pull", p);
    if (!ftPullKinds.has(key)) ftPullKinds.set(key, false);
  }
  renderPullSelection();
  renderTransferControls();
  const added = ftPullPaths.length - before;
  if (added > 0) toast("已添加 " + added + " 项到拉取列表");
  else if (paths && paths.length) toast("所选项目已在拉取列表中");
}

function isDialogCancel(e) {
  const text = errText(e).toLowerCase();
  return text.includes("cancel") || text.includes("取消");
}

async function onPickPushFiles() {
  if (!requireFileFeatureActive()) return;
  try {
    const res = await UIService.PickLocalFiles();
    if (Array.isArray(res) && res.length && fileFeatureActive()) {
      addPushPaths(res, new Map(res.map((p) => [ftKindKey("push", p), false])));
    }
  } catch (e) {
    if (!isDialogCancel(e)) toast("选择文件失败：" + errText(e), true);
  }
}

async function onPickPushFolder() {
  if (!requireFileFeatureActive()) return;
  try {
    const res = await UIService.PickLocalFolder("选择要推送到手机的文件夹");
    if (res && fileFeatureActive()) addPushPaths([res], new Map([[ftKindKey("push", res), true]]));
  } catch (e) {
    if (!isDialogCancel(e)) toast("选择文件夹失败：" + errText(e), true);
  }
}

async function onPickPullFolder() {
  if (!requireFileFeatureActive()) return;
  try {
    const res = await UIService.PickLocalFolder("选择电脑存放目录（拉取的文件将保存到这里）");
    if (res && fileFeatureActive()) setPullLocalDir(String(res));
  } catch (e) {
    if (!isDialogCancel(e)) toast("选择文件夹失败：" + errText(e), true);
  }
}

async function onStartPush() {
  if (ftRequestBusy || isTransferRunning()) return;
  if (!fileFeatureActive()) {
    toast("文件互传未开启或尚未在后台生效，请先到「功能」页开启并保存", true);
    return;
  }
  if (!sessionRunning()) {
    toast("请先连接手机并等待会话运行中", true);
    return;
  }
  if (!ftPushPaths.length) {
    toast("请先选择要推送的文件或目录", true);
    return;
  }
  const paths = ftPushPaths.slice();
  const remoteDir = ftPushRemoteDir || FT_DEFAULT_REMOTE_DIR;
  ftRequestBusy = true;
  renderTransferControls();
  try {
    await UIService.StartPush(paths, remoteDir);
    toast("已开始推送（同名文件将直接覆盖）");
    transferState = normalizeTransferState({ phase: "running", kind: "push", currentPercent: 0, percent: 0 });
    renderTransferTask();
    if (els.ftTaskCard) els.ftTaskCard.scrollIntoView({ behavior: "smooth", block: "nearest" });
    await pollTransferState();
  } catch (e) {
    toast("开始推送失败：" + errText(e), true);
  } finally {
    ftRequestBusy = false;
    renderTransferControls();
    renderTransferTask();
  }
}

async function onStartPull() {
  if (ftRequestBusy || isTransferRunning()) return;
  if (!fileFeatureActive()) {
    toast("文件互传未开启或尚未在后台生效，请先到「功能」页开启并保存", true);
    return;
  }
  if (!sessionRunning()) {
    toast("请先连接手机并等待会话运行中", true);
    return;
  }
  if (!ftPullPaths.length) {
    toast("请先选择要拉取的手机文件或目录", true);
    return;
  }
  if (!ftPullLocalDir) {
    toast("请先选择电脑存放目录", true);
    return;
  }
  const paths = ftPullPaths.slice();
  const localDir = ftPullLocalDir;
  ftRequestBusy = true;
  renderTransferControls();
  try {
    await UIService.StartPull(paths, localDir);
    toast("已开始拉取（电脑上已有同名文件时会自动重命名）");
    transferState = normalizeTransferState({ phase: "running", kind: "pull", currentPercent: 0, percent: 0 });
    renderTransferTask();
    if (els.ftTaskCard) els.ftTaskCard.scrollIntoView({ behavior: "smooth", block: "nearest" });
    await pollTransferState();
  } catch (e) {
    toast("开始拉取失败：" + errText(e), true);
  } finally {
    ftRequestBusy = false;
    renderTransferControls();
    renderTransferTask();
  }
}

async function onCancelTransfer() {
  if (ftRequestBusy || !isTransferRunning()) return;
  ftRequestBusy = true;
  renderTransferControls();
  try {
    await UIService.CancelTransfer();
    toast("正在取消传输…");
  } catch (e) {
    toast("取消传输失败：" + errText(e), true);
  } finally {
    ftRequestBusy = false;
    renderTransferControls();
    renderTransferTask();
    scheduleTransferPoll(100);
  }
}

// ---------- 手机目录浏览弹窗 ----------

function setPhoneDirError(msg) {
  els.phoneDirError.textContent = msg || "";
  els.phoneDirError.classList.toggle("hidden", !msg);
}

async function loadPhoneDir(p) {
  const session = phoneDir;
  if (!session) return;
  const seq = (session.loadSeq || 0) + 1;
  session.loadSeq = seq;
  session.busy = true;
  session.error = "";
  renderPhoneDir();
  try {
    const res = await UIService.ListPhoneDir(p);
    if (phoneDir !== session || session.loadSeq !== seq) return;
    const nextPath = (res && res.path) || p;
    if (nextPath !== session.path && els.phoneDirList) els.phoneDirList.scrollTop = 0;
    session.path = nextPath;
    session.parent = (res && res.parent) || "";
    session.entries = Array.isArray(res && res.entries) ? res.entries : [];
    session.error = "";
  } catch (e) {
    if (phoneDir !== session || session.loadSeq !== seq) return;
    session.error = errText(e);
  }
  session.busy = false;
  renderPhoneDir();
}

async function openPhoneDir(mode) {
  if (phoneDir) return;
  if (!fileFeatureActive()) {
    toast("文件互传未开启或尚未在后台生效，请先到「功能」页开启并保存", true);
    return;
  }
  if (!sessionRunning()) {
    toast("请先连接手机并等待会话运行中", true);
    return;
  }
  phoneDirPrevFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  const startPath = mode === "push" ? ftPushRemoteDir || FT_DEFAULT_REMOTE_DIR : "/sdcard";
  phoneDir = {
    mode,
    path: startPath,
    parent: "",
    entries: [],
    selected: new Map(),
    busy: true,
    error: "",
    loadSeq: 0,
  };
  const session = phoneDir;
  els.phoneDirTitle.textContent = mode === "push" ? "选择手机接收目录" : "选择要拉取的文件或目录";
  els.phoneDirHint.textContent =
    mode === "push"
      ? "点击文件夹进入，确认后把当前文件夹设为推送目标。"
      : "勾选要拉取的文件或文件夹（可跨目录多选）；点击文件夹名称进入浏览。";
  els.phoneDirCurrent.classList.toggle("hidden", mode !== "pull");
  setPhoneDirError("");
  els.phoneDirBackdrop.classList.remove("hidden");
  if (els.app) els.app.inert = true;
  document.addEventListener("keydown", onPhoneDirKeydown, true);
  renderPhoneDir();
  await loadPhoneDir(startPath);
  if (phoneDir !== session) return;
  if (session.error && startPath !== "/sdcard") {
    const originalErr = session.error;
    await loadPhoneDir("/sdcard");
    if (phoneDir !== session) return;
    if (!session.error) {
      session.error = "原目录不可用（" + originalErr + "），已打开 /sdcard";
      renderPhoneDir();
    }
  }
  renderTransferControls();
  setTimeout(() => {
    if (phoneDir === session) els.phoneDirClose.focus();
  }, 0);
}

function closePhoneDir(restoreFocus = true) {
  if (!phoneDir) return;
  phoneDir = null;
  els.phoneDirBackdrop.classList.add("hidden");
  if (els.app) els.app.inert = false;
  els.phoneDirList.replaceChildren();
  els.phoneDirList.scrollTop = 0;
  setPhoneDirError("");
  document.removeEventListener("keydown", onPhoneDirKeydown, true);
  renderTransferControls();
  if (restoreFocus && phoneDirPrevFocus && phoneDirPrevFocus.isConnected) phoneDirPrevFocus.focus();
  phoneDirPrevFocus = null;
}

function onPhoneDirKeydown(ev) {
  if (!phoneDir) return;
  if (ev.key === "Escape") {
    ev.preventDefault();
    ev.stopPropagation();
    closePhoneDir(true);
    return;
  }
  if (ev.key !== "Tab") return;
  const focusables = Array.from(els.phoneDirDialog.querySelectorAll("button:not([disabled]), input:not([disabled])")).filter(
    (el) => !el.closest(".hidden") && el.getClientRects().length > 0
  );
  if (!focusables.length) {
    ev.preventDefault();
    return;
  }
  const first = focusables[0];
  const last = focusables[focusables.length - 1];
  const active = document.activeElement;
  if (ev.shiftKey) {
    if (active === first || !els.phoneDirDialog.contains(active)) {
      ev.preventDefault();
      last.focus();
    }
  } else if (active === last || !els.phoneDirDialog.contains(active)) {
    ev.preventDefault();
    first.focus();
  }
}

function togglePhoneDirSelection(path, checked, entry) {
  if (!phoneDir) return;
  if (checked) phoneDir.selected.set(path, entry || { name: String(path).split("/").pop() || String(path), path, isDir: false });
  else phoneDir.selected.delete(path);
  renderPhoneDir();
}

function renderPhoneDirRow(e, mode) {
  const row = document.createElement("div");
  row.className = "phone-dir-row";
  if (mode === "pull") {
    const label = document.createElement("label");
    label.className = "phone-dir-check";
    const cb = document.createElement("input");
    cb.type = "checkbox";
    cb.checked = phoneDir && phoneDir.selected.has(e.path);
    cb.setAttribute("aria-label", "选择 " + e.name);
    cb.addEventListener("change", () => togglePhoneDirSelection(e.path, cb.checked, e));
    label.appendChild(cb);
    row.appendChild(label);
  }
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "phone-dir-entry " + (e.isDir ? "dir" : "file");
  btn.title = e.path;
  const icon = document.createElement("span");
  icon.className = "phone-dir-icon";
  icon.setAttribute("aria-hidden", "true");
  icon.textContent = e.isDir ? "📁" : "📄";
  const name = document.createElement("span");
  name.className = "phone-dir-name";
  name.textContent = e.name;
  btn.append(icon, name);
  if (e.isDir) {
    btn.addEventListener("click", () => {
      if (!phoneDir || phoneDir.busy) return;
      loadPhoneDir(e.path);
    });
  } else if (mode === "pull") {
    btn.addEventListener("click", () => {
      if (!phoneDir) return;
      togglePhoneDirSelection(e.path, !phoneDir.selected.has(e.path), e);
    });
  }
  row.appendChild(btn);
  return row;
}

function renderPhoneDir() {
  if (!phoneDir) return;
  const mode = phoneDir.mode;
  const busy = phoneDir.busy;
  els.phoneDirPath.textContent = phoneDir.path || "/sdcard";
  els.phoneDirPath.title = phoneDir.path || "/sdcard";
  els.phoneDirUp.disabled = busy || !phoneDir.parent;
  els.phoneDirRefresh.disabled = busy;
  els.phoneDirClose.disabled = false;
  els.phoneDirCancel.disabled = false;
  setPhoneDirError(phoneDir.error);

  const list = els.phoneDirList;
  let entries = phoneDir.entries || [];
  if (mode === "push") entries = entries.filter((e) => e.isDir);
  let emptyText = "";
  if (busy && !entries.length) {
    emptyText = "正在读取手机目录…";
  } else if (!entries.length && !phoneDir.error) {
    emptyText = mode === "push" ? "没有子文件夹，可点击“选择当前文件夹”" : "此目录为空";
  }
  updateVirtualList(list, entries, (e) => renderPhoneDirRow(e, mode), {
    rowHeight: PHONE_DIR_VROW_H,
    emptyText,
    emptyClass: "phone-dir-empty",
    fallbackHeight: 370,
  });

  if (mode === "push") {
    els.phoneDirConfirm.textContent = "选择当前文件夹";
    els.phoneDirConfirm.disabled = busy || !phoneDir.path;
    els.phoneDirConfirm.title = phoneDir.path ? "将 " + phoneDir.path + " 设为推送目录" : "";
    els.phoneDirCurrent.classList.add("hidden");
  } else {
    const n = phoneDir.selected.size;
    els.phoneDirConfirm.textContent = "拉取所选（" + n + "）";
    els.phoneDirConfirm.disabled = busy || n === 0;
    els.phoneDirConfirm.title = n === 0 ? "请先勾选文件或文件夹" : "拉取已勾选的项目";
    els.phoneDirCurrent.classList.remove("hidden");
    els.phoneDirCurrent.textContent = "拉取当前文件夹";
    els.phoneDirCurrent.disabled = busy || !phoneDir.path;
  }
}

function onPhoneDirConfirm() {
  if (!phoneDir || phoneDir.busy) return;
  if (!requireFileFeatureActive()) {
    closePhoneDir(true);
    return;
  }
  if (phoneDir.mode === "push") {
    const dir = phoneDir.path;
    closePhoneDir(true);
    setPushRemoteDir(dir);
    toast("推送目录已设为：" + dir);
    return;
  }
  const picks = [];
  const kinds = new Map();
  for (const [p, entry] of phoneDir.selected.entries()) {
    picks.push(p);
    kinds.set(p, !!(entry && entry.isDir));
  }
  closePhoneDir(true);
  if (picks.length) addPullPaths(picks, kinds);
}

function onPhoneDirCurrent() {
  if (!phoneDir || phoneDir.busy || phoneDir.mode !== "pull") return;
  if (!requireFileFeatureActive()) {
    closePhoneDir(true);
    return;
  }
  const dir = phoneDir.path;
  closePhoneDir(true);
  addPullPaths([dir], new Map([[dir, true]]));
}

Events.On("pair:update", (ev) => {
  const p = normalizePair(ev && ev.data);
  pairStatus = p;
  if (p.state === "need_connect") {
    connectMode = true;
    pairPanelOpen = true;
    switchTab("connect");
  }
  if (p.state === "connected") {
    connectMode = false;
    els.pairAddr.value = "";
    els.pairCode.value = "";
    els.connectAddr.value = "";
    showPairError(els.pairFormError, "");
    showPairError(els.connectFormError, "");
    toast("配对成功，已保存到手机列表");
    setTimeout(refreshState, 40);
  } else if (p.state === "failed" || p.state === "cancelled") {
    connectMode = false;
  }
  renderPair();
});

for (const btn of els.tabs) {
  btn.addEventListener("click", () => switchTab(btn.dataset.tab));
}
els.pairToggle.addEventListener("click", () => {
  pairPanelOpen = !pairPanelOpen;
  renderPair();
  if (pairPanelOpen) els.pairAddr.focus();
});
els.pairForm.addEventListener("submit", onStartPair);
els.connectForm.addEventListener("submit", onConnectDevice);
els.pairCancel.addEventListener("click", onCancelPair);
els.connectCancel.addEventListener("click", onCancelPair);
els.chkMic.addEventListener("change", onFeatureDraftChange);
els.chkClip.addEventListener("change", onFeatureDraftChange);
els.chkFile.addEventListener("change", onFeatureDraftChange);
els.chkTrayOnly.addEventListener("change", onFeatureDraftChange);
els.featureSave.addEventListener("click", onSaveFeatures);

els.ftPushPickFiles.addEventListener("click", onPickPushFiles);
els.ftPushPickFolder.addEventListener("click", onPickPushFolder);
els.ftPushClear.addEventListener("click", () => {
  if (!fileFeatureActive()) return;
  resetFtSelection("push");
  renderPushSelection();
  renderTransferControls();
});
els.ftPushDrop.addEventListener("click", onPickPushFiles);
els.ftPushDrop.addEventListener("keydown", (ev) => {
  if (ev.key === "Enter" || ev.key === " ") {
    ev.preventDefault();
    onPickPushFiles();
  }
});
for (const name of ["dragenter", "dragover"]) {
  els.ftPushDrop.addEventListener(name, () => {
    if (!fileFeatureActive() || ftRequestBusy) return;
    els.ftPushDrop.classList.add("drop-active");
  });
}
els.ftPushDrop.addEventListener("dragleave", (ev) => {
  if (!ev.relatedTarget || !els.ftPushDrop.contains(ev.relatedTarget)) els.ftPushDrop.classList.remove("drop-active");
});
els.ftPushDrop.addEventListener("drop", () => els.ftPushDrop.classList.remove("drop-active"));
for (const btn of els.ftQuickButtons) {
  btn.addEventListener("click", () => {
    if (!fileFeatureActive()) return;
    setPushRemoteDir(btn.dataset.ftQuick || FT_DEFAULT_REMOTE_DIR);
  });
}
els.ftPushBrowse.addEventListener("click", () => openPhoneDir("push"));
els.ftPushStart.addEventListener("click", onStartPush);
els.ftPullPickPhone.addEventListener("click", () => openPhoneDir("pull"));
els.ftPullClear.addEventListener("click", () => {
  if (!fileFeatureActive()) return;
  resetFtSelection("pull");
  renderPullSelection();
  renderTransferControls();
});
els.ftPullPickFolder.addEventListener("click", onPickPullFolder);
els.ftPullStart.addEventListener("click", onStartPull);
els.ftCancel.addEventListener("click", onCancelTransfer);

els.phoneDirClose.addEventListener("click", () => closePhoneDir(true));
els.phoneDirCancel.addEventListener("click", () => closePhoneDir(true));
els.phoneDirUp.addEventListener("click", () => {
  if (phoneDir && !phoneDir.busy && phoneDir.parent) loadPhoneDir(phoneDir.parent);
});
els.phoneDirRefresh.addEventListener("click", () => {
  if (phoneDir && !phoneDir.busy) loadPhoneDir(phoneDir.path);
});
els.phoneDirConfirm.addEventListener("click", onPhoneDirConfirm);
els.phoneDirCurrent.addEventListener("click", onPhoneDirCurrent);
els.phoneDirBackdrop.addEventListener("mousedown", (ev) => {
  els.phoneDirBackdrop._armed = ev.button === 0 && ev.target === els.phoneDirBackdrop;
});
els.phoneDirBackdrop.addEventListener("click", (ev) => {
  const shouldCancel = !!els.phoneDirBackdrop._armed && ev.target === els.phoneDirBackdrop && phoneDir && !phoneDir.busy;
  els.phoneDirBackdrop._armed = false;
  if (shouldCancel) closePhoneDir(true);
});

Events.On("transfer:files-dropped", async (ev) => {
  els.ftPushDrop.classList.remove("drop-active");
  const data = ev && ev.data;
  const files = Array.isArray(data && data.files) ? data.files.filter((f) => typeof f === "string" && f.trim()) : [];
  if (!files.length) return;
  if (activeTab !== "filetransfer" || phoneDir) return;
  if (!requireFileFeatureActive()) return;
  try {
    const kinds = await resolvePushPathKinds(files);
    if (activeTab !== "filetransfer" || phoneDir || !fileFeatureActive()) return;
    addPushPaths(files, kinds);
  } catch (e) {
    if (activeTab !== "filetransfer" || phoneDir || !fileFeatureActive()) return;
    addPushPaths(files);
  }
});
els.refreshBtn.addEventListener("click", async () => {
  await refreshState();
  toast("已刷新");
});
els.connectHelpBtn.addEventListener("click", () => {
  setConnectHelpOpen(!connectHelpOpen);
});
document.addEventListener("click", (ev) => {
  if (!connectHelpOpen) return;
  if (els.connectHelpBtn.contains(ev.target) || els.connectHelpPopover.contains(ev.target)) return;
  setConnectHelpOpen(false);
});
document.addEventListener("keydown", (ev) => {
  if (ev.key === "Escape" && connectHelpOpen) {
    ev.preventDefault();
    setConnectHelpOpen(false, true);
  }
});
els.disconnectAll.addEventListener("click", onDisconnectAll);
els.deleteCancel.addEventListener("click", () => {
  if (!deleteDialogBusy) closeDeleteDialog(true);
});
els.deleteConfirm.addEventListener("click", onConfirmDelete);
els.deleteBackdrop.addEventListener("mousedown", (ev) => {
  deleteBackdropArmed = ev.button === 0 && ev.target === els.deleteBackdrop;
});
els.deleteBackdrop.addEventListener("mouseup", (ev) => {
  if (ev.target !== els.deleteBackdrop) deleteBackdropArmed = false;
});
els.deleteBackdrop.addEventListener("click", (ev) => {
  const shouldCancel = deleteBackdropArmed && ev.target === els.deleteBackdrop && !deleteDialogBusy;
  deleteBackdropArmed = false;
  if (shouldCancel) closeDeleteDialog(true);
});
els.logsClear.addEventListener("click", () => {
  els.logsView.replaceChildren();
  toast("已清空当前显示");
});

async function loadInitialState() {
  // 首屏只读本地存档：已保存无线手机立即显示（默认离线），不等待 ADB / getprop。
  try {
    const saved = await UIService.GetSavedState();
    if (saved && !stateRefreshed) {
      state = saved;
      applyTransferDirsFromState(saved);
      pairStatus = normalizePair(saved.pair);
      if (isActive(pairStatus.state) || pairStatus.state === "need_connect") {
        pairPanelOpen = true;
        connectMode = pairStatus.state === "need_connect" || connectMode;
      }
      setBackendBadge(!!saved.backendAlive);
      render();
    }
  } catch (e) {
    // 首屏快速读取失败时交由后面的完整刷新处理并提示。
  }
  try {
    await refreshState();
  } finally {
    // 本地读取与完整刷新都失败时仍需允许窗口按静态框架显示，不能一直等后端兜底超时。
    if (!windowReadySent) notifyWindowReady();
  }
}

window.addEventListener("focus", () => {
  if (activeTab === "connect") {
    if (!document.hidden) refreshState(true);
    startConnectPoll();
  }
  if (activeTab === "filetransfer") {
    if (!document.hidden) refreshState(true);
    startTransferTab();
  }
});
window.addEventListener("blur", () => {
  stopConnectPoll();
  if (activeTab === "filetransfer") stopTransferTab();
});
document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    stopConnectPoll();
    stopLogs();
    stopTransferTab();
    return;
  }
  if (activeTab === "connect") {
    startConnectPoll();
    refreshState(true);
  }
  if (activeTab === "logs") startLogs();
  if (activeTab === "filetransfer") {
    refreshState(true);
    startTransferTab();
  }
});
window.addEventListener("pagehide", () => {
  stopConnectPoll();
  stopLogs();
  stopTransferTab();
});
initWindowControls();
initFileTransferDefaults();
switchTab("connect");
loadInitialState();