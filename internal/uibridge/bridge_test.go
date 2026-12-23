package uibridge

import (
	"path/filepath"
	"testing"
	"time"
)

func TestHubRingBuffer(t *testing.T) {
	h := NewHub(3)
	for _, s := range []string{"一", "二", "三", "四"} {
		h.Add("info", s)
	}
	entries, last := h.Since(0)
	if last != 4 {
		t.Fatalf("last=%d", last)
	}
	if len(entries) != 3 || entries[0].Text != "二" || entries[2].Text != "四" || entries[0].Seq != 2 {
		t.Fatalf("entries=%+v", entries)
	}
	more, last := h.Since(3)
	if last != 4 || len(more) != 1 || more[0].Text != "四" {
		t.Fatalf("增量结果不对：%+v last=%d", more, last)
	}
}

func TestBridgeStartFetchAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bin", "ui-bridge.json")
	hub := NewHub(10)
	hub.Add("ok", "第一行")
	br, err := Start(path, hub, "test", 1234)
	if err != nil {
		t.Fatal(err)
	}
	client, err := OpenClient(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if client.Instance == "" {
		t.Fatal("发现文件应包含日志实例标识")
	}
	if err := client.Ping(); err != nil {
		t.Fatal(err)
	}
	entries, last, err := client.Logs(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Text != "第一行" || last != 1 {
		t.Fatalf("entries=%+v last=%d", entries, last)
	}
	hub.Add("warn", "第二行")
	entries, last, err = client.Logs(last)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Text != "第二行" || entries[0].Kind != "warn" || last != 2 {
		t.Fatalf("增量 entries=%+v last=%d", entries, last)
	}
	br.Close()
	if _, err := OpenClient(path, time.Second); err == nil {
		t.Fatal("关闭后应删除发现文件")
	}
}

func TestOpenClientMissing(t *testing.T) {
	if _, err := OpenClient(filepath.Join(t.TempDir(), "none.json"), time.Millisecond); err == nil {
		t.Fatal("缺少发现文件应报错")
	}
}
