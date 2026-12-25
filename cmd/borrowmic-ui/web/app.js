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
};

const ACTIVE_STATES = ["pairing", "discovering", "connecting"];
const PHONE_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="6" y="2.5" width="12" height="19" rx="2.5"/><path d="M10.5 18.5h3"/></svg>';
const MAX_LOG_LINES = 800;
const CONNECT_POLL_MS = 1500;
const LOG_POLL_MS = 1500;

let state = null;
let pairStatus = { state: "idle", message: "", logs: [] };
let pairPanelOpen = false;
let connectMode = false;
let featureSaving = false;
let featureDirty = false;
let featureError = "";
let featureDraft = { mic: true, clip: true, tray: false };
let featureBaseline = { mic: true, clip: true, tray: false };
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

// 后台实际生效的麦克风与剪贴板开关均关闭时，前端禁用所有设备的“连接”按钮。
function appliedFeaturesOff(st) {
  if (!st || !st.backendAlive) return false;
  return !st.appliedMicEnabled && !st.appliedClipboardSync;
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
  notifyWindowReady();
}

function featureValuesOfState(st) {
  return {
    mic: !!(st && st.micEnabled),
    clip: !!(st && st.clipboardSync),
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
  els.chkTrayOnly.checked = base.tray;
}

function updateFeatureDirty() {
  featureDirty =
    featureDraft.mic !== featureBaseline.mic ||
    featureDraft.clip !== featureBaseline.clip ||
    featureDraft.tray !== featureBaseline.tray;
}

function featureSummary(mic, clip) {
  return (mic ? "麦克风开启" : "麦克风关闭") + " · " + (clip ? "剪贴板同步开启" : "剪贴板同步关闭");
}

function renderFeatureControls() {
  const disabled = featureSaving;
  els.chkMic.disabled = disabled;
  els.chkClip.disabled = disabled;
  els.chkTrayOnly.disabled = disabled;
  els.chkFile.disabled = true;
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
    };
    if (applied.mic !== saved.mic || applied.clip !== saved.clip) {
      text = "配置已保存，但后台当前生效：" + featureSummary(applied.mic, applied.clip);
      tone = "warn";
    } else {
      text = "后台当前生效：" + featureSummary(applied.mic, applied.clip);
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
  const tray = els.chkTrayOnly.checked;
  const hadBackend = !!state.backendAlive;
  const trayChanged = tray !== !!state.startInTray;
  renderFeatureControls();
  try {
    await UIService.SaveFeatures(mic, clip, tray);
    featureDraft = { mic, clip, tray };
    featureBaseline = { mic, clip, tray };
    state.micEnabled = mic;
    state.clipboardSync = clip;
    state.startInTray = tray;
    if (hadBackend) {
      state.appliedMicEnabled = mic;
      state.appliedClipboardSync = clip;
    }
    featureDirty = false;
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
els.chkTrayOnly.addEventListener("change", onFeatureDraftChange);
els.featureSave.addEventListener("click", onSaveFeatures);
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
});
window.addEventListener("blur", () => {
  stopConnectPoll();
});
document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    stopConnectPoll();
    stopLogs();
    return;
  }
  if (activeTab === "connect") {
    startConnectPoll();
    refreshState(true);
  }
  if (activeTab === "logs") startLogs();
});
window.addEventListener("pagehide", () => {
  stopConnectPoll();
  stopLogs();
});
initWindowControls();
switchTab("connect");
loadInitialState();