package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileTransferWebAssets(t *testing.T) {
	read := func(parts ...string) string {
		t.Helper()
		path := filepath.Join(append([]string{"web"}, parts...)...)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读取 %s 失败：%v", path, err)
		}
		return string(data)
	}

	index := read("index.html")
	for _, want := range []string{
		`id="ft-push-count"`,
		`id="ft-pull-count"`,
		"电脑上已有同名文件时会自动重命名",
		"同名文件会直接覆盖",
		"同名文件会直接覆盖且无法撤销。",
		"目录可展开查看全部内容",
		`<h1>借麦 <span class="titlebar-en">BorrowMic</span></h1>`,
		`id="version"`,
		"把手机当作电脑麦克风 · 剪贴板同步 · 文件互传",
		"关闭设置窗口只会释放界面资源，不会停止功能使用；后台继续驻留托盘。",
		"关闭设置页面传输在后台继续，不会中断。",
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	for _, banned := range []string{
		"借麦设置",
		"BorrowMic · 把手机当作电脑麦克风",
		"关闭设置窗口会结束设置程序",
		"传输按需启动 scrcpy",
		"电脑上的同名文件会直接覆盖",
		"推送后不会自动扫描媒体库",
		"图片和视频不保证自动出现在相册时间线",
		"ft-task-hint",
		"关闭设置窗口后传输在后台继续，重新打开设置页可查看进度与结果",
		"实际速度受 USB / Wi‑Fi、手机存储与 ADB 实现影响",
		"完成时会显示 adb 汇报的速度",
		"传输使用 adb，关闭设置页面不会中断传输。",
		"文件较多时耗时更长",
		"建议分批或按目录传输",
	} {
		if strings.Contains(index, banned) {
			t.Errorf("index.html 仍残留 %q", banned)
		}
	}
	tabOrder := []string{`data-tab="connect"`, `data-tab="filetransfer"`, `data-tab="features"`, `data-tab="logs"`}
	lastPos := -1
	for _, marker := range tabOrder {
		pos := strings.Index(index, marker)
		if pos <= lastPos {
			t.Errorf("index.html Tab 顺序不正确：%q 应排在连接之后、功能之前", marker)
		}
		lastPos = pos
	}

	app := read("app.js")
	for _, want := range []string{
		"const VIRTUAL_BUFFER_ROWS = 3;",
		"function updateVirtualList(",
		"function toggleFtDir(",
		"function resolvePushPathKinds(",
		"UIService.ListLocalDir(",
		"PHONE_DIR_VROW_H",
		"电脑上已有同名文件时会自动重命名",
		"function applyTransferDirsFromState(",
		"function requireFileFeatureActive(",
		"UIService.SavePushRemoteDir(",
		"UIService.SavePullLocalDir(",
		"els.ftPullPickFolder.disabled = pickDisabled;",
		"els.ftPushPickFiles.disabled = pickDisabled;",
		"els.ftPushPickFolder.disabled = pickDisabled;",
		"els.ftPushClear.disabled = !canUse;",
		"els.ftPullClear.disabled = !canUse;",
		"btn.disabled = !canUse;",
		`els.ftPushDrop.classList.toggle("disabled", dropDisabled);`,
		"els.ftPushDrop.setAttribute(\"aria-disabled\", dropDisabled ? \"true\" : \"false\");",
		"function setPushRemoteDir(",
		"function setPullLocalDir(",
		"文件互传已关闭。请先到「功能」页开启「文件互传」并保存。",
		"请先在「连接」页连接手机并等待会话处于“使用中”；不建议一次传输大量文件：传输使用 adb，不支持断点续传。",
		"不建议一次传输大量文件：传输使用 adb，不支持断点续传。",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
	for _, banned := range []string{
		"truncated",
		"仅显示前 2000 项",
		"电脑上的同名文件会直接覆盖",
		"els.ftPullPickFolder.disabled = ftRequestBusy;",
		"els.ftPushPickFiles.disabled = ftRequestBusy;",
		"els.ftPushPickFolder.disabled = ftRequestBusy;",
	} {
		if strings.Contains(app, banned) {
			t.Errorf("app.js 仍包含已移除内容 %q", banned)
		}
	}

	css := read("styles.css")
	for _, want := range []string{
		"max-height: 260px;",
		".ft-vspacer",
		".ft-tree-main",
		".ft-tree-count",
		"height: 34px;",
		".titlebar-en",
		".ft-drop.disabled",
		".ft-path-list.disabled",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css 缺少 %q", want)
		}
	}

	binding := read("bindings", "borrowmic", "cmd", "borrowmic-ui", "uiservice.js")
	for _, want := range []string{
		"export function ListLocalDir(path)",
		"export function SavePushRemoteDir(remoteDir)",
		"export function SavePullLocalDir(localDir)",
	} {
		if !strings.Contains(binding, want) {
			t.Errorf("UIService 绑定缺少 %q", want)
		}
	}
	models := read("bindings", "borrowmic", "internal", "settings", "models.js")
	for _, want := range []string{`"pushRemoteDir"`, `"pullLocalDir"`} {
		if !strings.Contains(models, want) {
			t.Errorf("settings State 模型缺少 %q", want)
		}
	}
}
