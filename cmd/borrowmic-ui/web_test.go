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
		"目录可展开查看全部内容",
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html 缺少 %q", want)
		}
	}
	if strings.Contains(index, "电脑上的同名文件会直接覆盖") {
		t.Error("index.html 仍残留拉取直接覆盖的旧文案")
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
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 缺少 %q", want)
		}
	}
	for _, banned := range []string{"truncated", "仅显示前 2000 项", "电脑上的同名文件会直接覆盖"} {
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
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css 缺少 %q", want)
		}
	}

	binding := read("bindings", "borrowmic", "cmd", "borrowmic-ui", "uiservice.js")
	if !strings.Contains(binding, "export function ListLocalDir(path)") {
		t.Error("UIService 绑定缺少 ListLocalDir")
	}
}
