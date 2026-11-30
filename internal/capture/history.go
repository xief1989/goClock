package capture

import (
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"
)

// 截图历史：每次截图完成都在 %LOCALAPPDATA%\GoClock\history 存一份 PNG，只留最近若干张，方便找回刚才那张。

// historySubDir 是截图历史在本地数据目录下的位置。
const historySubDir = `GoClock\history`

// HistoryKeep 是截图历史保留的张数。
const HistoryKeep = 50

// historyName 是历史文件名的格式：按毫秒命名，文件名的字典序就是时间先后。只认这种名字，目录里别的文件一概不动。
var historyName = regexp.MustCompile(`^\d{8}_\d{6}_\d{3}\.png$`)

// historyMu 让同时进行的保存与清理排队，免得一边写一边删。
var historyMu sync.Mutex

// HistoryDir 返回截图历史目录（%LOCALAPPDATA% 下，不随漫游配置同步），不保证已经存在。
func HistoryDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("无法定位本地数据目录：%w", err)
	}
	return filepath.Join(base, historySubDir), nil
}

// SaveHistory 把截图存进历史目录，再删掉最旧的、只留最近 keep 张。返回保存的路径。
func SaveHistory(dir string, img image.Image, t time.Time, keep int) (string, error) {
	historyMu.Lock()
	defer historyMu.Unlock()
	path := filepath.Join(dir, historyFileName(t))
	for fileExists(path) {
		// 同一毫秒里存了两张：往后挪一毫秒，保持名字的格式与先后顺序。
		t = t.Add(time.Millisecond)
		path = filepath.Join(dir, historyFileName(t))
	}
	if err := SavePNG(img, path); err != nil {
		return "", err
	}
	files := HistoryFiles(dir)
	for _, old := range files[:max(0, len(files)-keep)] {
		_ = os.Remove(old)
	}
	return path, nil
}

// historyFileName 按毫秒生成历史文件名，如 20261130_153012_123.png。
func historyFileName(t time.Time) string {
	return t.Format("20060102_150405") + fmt.Sprintf("_%03d.png", t.Nanosecond()/1e6)
}

// LatestHistory 返回最新的一张历史截图的路径，没有时返回空串。
func LatestHistory(dir string) string {
	files := HistoryFiles(dir)
	if len(files) == 0 {
		return ""
	}
	return files[len(files)-1]
}

// HistoryCount 返回历史截图的张数。
func HistoryCount(dir string) int {
	return len(HistoryFiles(dir))
}

// ClearHistory 删掉全部历史截图（只删按历史格式命名的文件）。
func ClearHistory(dir string) error {
	historyMu.Lock()
	defer historyMu.Unlock()
	var firstErr error
	for _, f := range HistoryFiles(dir) {
		if err := os.Remove(f); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// LoadPNG 读出一张 PNG，转成 RGBA。
func LoadPNG(path string) (*image.RGBA, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("读取图片失败：%w", err)
	}
	if rgba, ok := src.(*image.RGBA); ok && rgba.Rect.Min == (image.Point{}) {
		return rgba, nil
	}
	b := src.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Rect, src, b.Min, draw.Src)
	return rgba, nil
}

// HistoryFiles 按时间先后（旧的在前）列出历史截图的完整路径，目录不存在时返回空。
func HistoryFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && historyName.MatchString(e.Name()) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	slices.Sort(out)
	return out
}

// fileExists 判断文件是否存在。
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
