package capture

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistorySaveKeepsLatest(t *testing.T) {
	dir := t.TempDir()
	// 目录里用户自己放的文件不能被清理掉。
	other := filepath.Join(dir, "note.png")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	img.SetRGBA(1, 1, color.RGBA{0x12, 0x34, 0x56, 0xFF})
	base := time.Date(2026, 11, 30, 15, 30, 12, 0, time.Local)

	var last string
	for i := range 5 {
		// 前两张在同一毫秒，应自动错开而不是互相覆盖。
		at := base.Add(time.Duration(max(i-1, 0)) * time.Second)
		p, err := SaveHistory(dir, img, at, 3)
		if err != nil {
			t.Fatal(err)
		}
		last = p
	}
	if n := HistoryCount(dir); n != 3 {
		t.Errorf("只应保留 3 张，实际 %d", n)
	}
	if got := LatestHistory(dir); got != last || filepath.Base(got) != "20261130_153015_000.png" {
		t.Errorf("最新一张应是最后保存的，实际 %q（最后保存 %q）", got, last)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("不是历史格式的文件不应被删：%v", err)
	}
	back, err := LoadPNG(last)
	if err != nil {
		t.Fatal(err)
	}
	if back.RGBAAt(1, 1) != (color.RGBA{0x12, 0x34, 0x56, 0xFF}) || back.Rect != img.Rect {
		t.Errorf("读回的图片与保存的不一致")
	}

	if err := ClearHistory(dir); err != nil {
		t.Fatal(err)
	}
	if HistoryCount(dir) != 0 || LatestHistory(dir) != "" {
		t.Error("清空后不应再有历史截图")
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("清空历史不应删掉别的文件：%v", err)
	}
}

func TestHistoryMissingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "none")
	if LatestHistory(dir) != "" || HistoryCount(dir) != 0 || ClearHistory(dir) != nil {
		t.Error("目录不存在时应当当作没有历史")
	}
}
