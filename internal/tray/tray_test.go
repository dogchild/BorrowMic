package tray

import (
	"testing"

	"borrowmic/internal/brandicon"
)

func TestCreateIconFromTrayPNG(t *testing.T) {
	h, err := createIconFromPNG(brandicon.TrayPNG)
	if err != nil {
		t.Fatalf("托盘图标创建失败：%v", err)
	}
	if h == 0 {
		t.Fatal("托盘图标句柄为空")
	}
	procDestroyIcon.Call(uintptr(h))
}

func TestCreateIconRejectsEmpty(t *testing.T) {
	if _, err := createIconFromPNG(nil); err == nil {
		t.Fatal("空图标数据应报错")
	}
}
