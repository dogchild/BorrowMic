import { Events } from "/wails/runtime.js";
import { UIService } from "./bindings/borrowmic/cmd/borrowmic-ui/index.js";

const $ = (id) => document.getElementById(id);

const els = {
  version: $("version"),
  adbWarning: $("adb-warning"),
  refreshBtn: $("refresh-btn"),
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
  toast: $("toast"),
};

const ACTIVE_STATES = ["pairing", "discovering", "connecting"];
const PHONE_SVG =
  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="6" y="2.5" width="12" height="19" rx="2.5"/><path d="M10.5 18.5h3"/></svg>';

let state = null;
let pairStatus = { state: "idle", message: "", logs: [] };
let pairPanelOpen = false;
let connectMode = false;
let savingFeatures = false;
let toastTimer = 0;

function errText(e) {
  if (!e) return "未知错误";
  if (typeof e === "string") return e;
  return e.message || String(e);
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

async function refreshState() {
  try {
    const st = await UIService.GetState();
    state = st;
    pairStatus = normalizePair(st.pair);
    if (isActive(pairStatus.state) || pairStatus.state === "need_connect") {
      pairPanelOpen = true;
      connectMode = pairStatus.state === "need_connect" || connectMode;
    }
    render();
  } catch (e) {
    toast("读取设置失败：" + errText(e), true);
  }
}

function render() {
  if (!state) return;
  els.version.textContent = "v" + state.version;
  els.adbWarning.classList.toggle("hidden", !!state.adbReady);
  if (!state.adbReady) {
    els.adbWarning.textContent = "未找到 scrcpy\\adb.exe，无法检测有线设备或执行配对；请确认 scrcpy 目录完整。";
  }
  els.chkMic.checked = !!state.micEnabled;
  els.chkClip.checked = !!state.clipboardSync;
  renderDevices();
  renderPair();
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
  els.deviceList.replaceChildren();
  const devices = (state && state.devices) || [];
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
    p.textContent = "用 USB 连接手机，或点击下方“配对新手机”完成无线配对。";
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
  const row = document.createElement("div");
  row.className = "device-row" + (isUsb ? " usb" : "");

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

  const meta = document.createElement("div");
  meta.className = "device-meta";
  meta.textContent = formatAddress(d);

  const sub = document.createElement("div");
  sub.className = "device-sub";
  if (isUsb) {
    sub.textContent = "当前通过 USB 连接（" + d.address + "）· 插上即用，无需配对或删除";
  } else {
    const pieces = [];
    if (d.address) pieces.push(d.address);
    if (d.lastConnectedAt) pieces.push("最近连接 " + d.lastConnectedAt);
    sub.textContent = pieces.join(" · ") || "暂无连接地址";
  }

  main.append(title, meta, sub);

  const actions = document.createElement("div");
  actions.className = "device-actions";
  if (isUsb) {
    const note = document.createElement("span");
    note.className = "wired-note";
    note.textContent = "当前在线";
    actions.appendChild(note);
  } else {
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
    delBtn.addEventListener("click", () => deleteDevice(d));
    actions.appendChild(delBtn);
  }

  row.append(avatar, main, actions);
  return row;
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

async function deleteDevice(d) {
  const label = d.name || d.model || d.address;
  const ok = window.confirm(
    "确定删除已保存的无线手机“" + label + "”吗？\n\n删除后需要重新配对才能自动连接；手机上的配对记录不受影响。"
  );
  if (!ok) return;
  try {
    await UIService.DeleteDevice(d.id);
    toast("已删除：" + label);
    await refreshState();
  } catch (e) {
    toast("删除失败：" + errText(e), true);
  }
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

async function onFeatureChange() {
  if (savingFeatures || !state) return;
  savingFeatures = true;
  const mic = els.chkMic.checked;
  const clip = els.chkClip.checked;
  try {
    await UIService.SetFeatures(mic, clip);
    state.micEnabled = mic;
    state.clipboardSync = clip;
    toast("已保存，下次启动借麦时生效");
  } catch (e) {
    toast("保存失败：" + errText(e), true);
    els.chkMic.checked = !!state.micEnabled;
    els.chkClip.checked = !!state.clipboardSync;
  } finally {
    savingFeatures = false;
  }
}

Events.On("pair:update", (ev) => {
  const p = normalizePair(ev && ev.data);
  pairStatus = p;
  if (p.state === "need_connect") {
    connectMode = true;
    pairPanelOpen = true;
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

els.pairToggle.addEventListener("click", () => {
  pairPanelOpen = !pairPanelOpen;
  renderPair();
  if (pairPanelOpen) els.pairAddr.focus();
});
els.pairForm.addEventListener("submit", onStartPair);
els.connectForm.addEventListener("submit", onConnectDevice);
els.pairCancel.addEventListener("click", onCancelPair);
els.connectCancel.addEventListener("click", onCancelPair);
els.chkMic.addEventListener("change", onFeatureChange);
els.chkClip.addEventListener("change", onFeatureChange);
els.refreshBtn.addEventListener("click", async () => {
  await refreshState();
  toast("已刷新");
});

refreshState();