package ui

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/lxn/walk"
	dcl "github.com/lxn/walk/declarative"

	"goclock/internal/capture"
	"goclock/internal/crashlog"
)

// recordHistory 在后台把截图存进截图历史；设置里关掉了就不存。存好后如果正看着「截图历史」页签就刷新列表。
// 历史只是个方便，存不下来（磁盘满、没权限）也不打扰用户。
func (a *App) recordHistory(img *image.RGBA) {
	if a.settings.ShotHistoryOff || img == nil {
		return
	}
	at := time.Now()
	go func() {
		err := crashlog.Guard("保存截图历史", func() error {
			dir, err := capture.HistoryDir()
			if err != nil {
				return err
			}
			_, err = capture.SaveHistory(dir, img, at, capture.HistoryKeep)
			return err
		})
		if err == nil {
			safeSynchronize(a.mw, func() {
				if a.onTab(tabHistory) {
					a.histPage.refresh()
				}
			})
		}
	}()
}

// buildHistoryMenu 创建托盘里的「截图历史」子菜单。
func (a *App) buildHistoryMenu() (*walk.Action, error) {
	menu, err := walk.NewMenu()
	if err != nil {
		return nil, err
	}
	for _, it := range []struct {
		text string
		fn   func()
	}{
		{"钉出上一张", a.pinLatestHistory},
		{"复制上一张", a.copyLatestHistory},
		{"打开历史文件夹", a.openHistoryFolder},
	} {
		act := walk.NewAction()
		act.SetText(it.text)
		act.Triggered().Attach(it.fn)
		if err := menu.Actions().Add(act); err != nil {
			return nil, err
		}
	}
	act := walk.NewMenuAction(menu)
	act.SetText("截图历史")
	return act, nil
}

// latestHistory 读出最新的一张历史截图；没有时提示一下并返回 false。
func (a *App) latestHistory() (*image.RGBA, bool) {
	dir, err := capture.HistoryDir()
	if err != nil {
		errorBox(nil, err.Error())
		return nil, false
	}
	path := capture.LatestHistory(dir)
	if path == "" {
		msg := "还没有截图历史。"
		if a.settings.ShotHistoryOff {
			msg += "\n\n截图历史已在「截图设置」里关闭。"
		}
		walk.MsgBox(nil, appName, msg, walk.MsgBoxIconInformation|walk.MsgBoxOK|walk.MsgBoxSetForeground)
		return nil, false
	}
	img, err := capture.LoadPNG(path)
	if err != nil {
		errorBox(nil, "读取历史截图失败："+err.Error())
		return nil, false
	}
	return img, true
}

// pinLatestHistory 把上一张截图钉在鼠标附近。
func (a *App) pinLatestHistory() {
	if img, ok := a.latestHistory(); ok {
		a.pinHistoryImage(img)
	}
}

// pinHistoryImage 把一张历史截图钉在鼠标附近，太大时缩到显示器可用区域的八成以内。
func (a *App) pinHistoryImage(img *image.RGBA) {
	at := capture.CursorPos()
	work := capture.MonitorAt(at).Work
	zoom := min(1, float64(work.Dy())*0.8/float64(img.Rect.Dy()), float64(work.Dx())*0.8/float64(img.Rect.Dx()))
	// 托盘菜单在屏幕右下角，以鼠标处为左上角会有一大半出了屏幕，挪回这块显示器的可用区域以内。
	w, h := int(float64(img.Rect.Dx())*zoom), int(float64(img.Rect.Dy())*zoom)
	at.X = max(work.Min.X, min(at.X, work.Max.X-w))
	at.Y = max(work.Min.Y, min(at.Y, work.Max.Y-h))
	a.pinImage(img, at, zoom)
}

// copyLatestHistory 把上一张截图复制到剪贴板。
func (a *App) copyLatestHistory() {
	if img, ok := a.latestHistory(); ok {
		a.copyImage(img, false)
	}
}

// openHistoryFolder 在资源管理器里打开截图历史目录，选中最新的一张。
func (a *App) openHistoryFolder() {
	dir, err := capture.HistoryDir()
	if err != nil {
		errorBox(nil, err.Error())
		return
	}
	if latest := capture.LatestHistory(dir); latest != "" {
		selectInExplorer(latest)
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		errorBox(nil, "无法创建目录："+err.Error())
		return
	}
	_ = exec.Command("explorer.exe", dir).Start()
}

// historyDirText 返回「截图设置」页上显示的截图历史目录，定位不到时显示原因。
func historyDirText() string {
	dir, err := capture.HistoryDir()
	if err != nil {
		return err.Error()
	}
	return dir
}

// historyChanged 响应设置页的「保留截图历史」复选框；关掉时问一句要不要把已有的历史一起删掉。
func (a *App) historyChanged() {
	off := !a.historyCheck.Checked()
	if off == a.settings.ShotHistoryOff {
		return
	}
	a.settings.ShotHistoryOff = off
	a.saveSettings()
	if !off {
		return
	}
	dir, err := capture.HistoryDir()
	if err != nil {
		return
	}
	if n := capture.HistoryCount(dir); n > 0 && confirmBox(a.mw, fmt.Sprintf("以后不再保留截图历史。已有的 %d 张历史截图要一起删掉吗？\n\n删掉后不能恢复。", n)) {
		if err := capture.ClearHistory(dir); err != nil {
			errorBox(a.mw, "删除历史截图失败："+err.Error())
		}
	}
}

// ---------- 主窗口的「截图历史」页签 ----------

// historyPreviewMax 是预览图的最长边：长截图可能有几万像素高，先缩小再交给控件，免得建出几百 MB 的位图。
const historyPreviewMax = 1600

// historyItem 是历史列表里的一张截图。
type historyItem struct {
	path  string
	at    time.Time
	size  image.Point
	bytes int64
}

// readHistoryItem 读出一张历史截图的时间、尺寸与文件大小；尺寸只读 PNG 文件头，不解码整张图。
func readHistoryItem(path string) historyItem {
	it := historyItem{path: path}
	if info, err := os.Stat(path); err == nil {
		it.bytes, it.at = info.Size(), info.ModTime()
	}
	// 文件名形如 20261130_153012_123.png，比修改时间更准（复制、还原过的文件修改时间会变）。
	if name := filepath.Base(path); len(name) >= 15 {
		if t, err := time.ParseInLocation("20060102_150405", name[:15], time.Local); err == nil {
			it.at = t
		}
	}
	if f, err := os.Open(path); err == nil {
		if cfg, err := png.DecodeConfig(f); err == nil {
			it.size = image.Pt(cfg.Width, cfg.Height)
		}
		f.Close()
	}
	return it
}

// historyModel 是截图历史的表格数据，最新的在最上面。
type historyModel struct {
	walk.TableModelBase
	items []historyItem
}

// RowCount 返回表格行数。
func (m *historyModel) RowCount() int {
	return len(m.items)
}

// Value 返回单元格要展示的内容。
func (m *historyModel) Value(row, col int) interface{} {
	if row < 0 || row >= len(m.items) {
		return ""
	}
	it := m.items[row]
	switch col {
	case 0:
		return it.at.Format("01-02 15:04:05")
	case 1:
		return fmt.Sprintf("%d×%d", it.size.X, it.size.Y)
	case 2:
		return humanSize(it.bytes)
	}
	return ""
}

// historyPage 是主窗口的「截图历史」页签：左边列表，右边预览选中的那张。
type historyPage struct {
	app     *App
	model   *historyModel
	tv      *walk.TableView
	view    *walk.ImageView
	info    *walk.Label
	bmp     *walk.Bitmap
	btnPin  *walk.PushButton
	btnCopy *walk.PushButton
	btnSave *walk.PushButton
	btnOpen *walk.PushButton
	// previewPath 是正在预览的文件；previewSeq 用来丢弃过时的预览（后台还在读上一张时又换了选中项）。
	previewPath string
	previewSeq  int
}

// historyTabPage 生成「截图历史」页签。
func (a *App) historyTabPage() dcl.TabPage {
	p := a.histPage
	return dcl.TabPage{
		Title:  "截图历史",
		Layout: dcl.VBox{Margins: dcl.Margins{Left: 8, Top: 8, Right: 8, Bottom: 6}, Spacing: 8},
		Children: []dcl.Widget{
			dcl.HSplitter{
				Children: []dcl.Widget{
					dcl.TableView{
						AssignTo:              &p.tv,
						Model:                 p.model,
						AlternatingRowBG:      true,
						LastColumnStretched:   true,
						StretchFactor:         1,
						OnCurrentIndexChanged: p.selectionChanged,
						OnItemActivated:       p.pinSelected,
						Columns: []dcl.TableViewColumn{
							{Title: "时间", Width: 120},
							{Title: "尺寸", Width: 90, Alignment: dcl.AlignFar},
							{Title: "大小", Alignment: dcl.AlignFar},
						},
					},
					dcl.ImageView{
						AssignTo:      &p.view,
						Mode:          dcl.ImageViewModeShrink,
						Background:    dcl.SolidColorBrush{Color: walk.RGB(0xF3, 0xF4, 0xF6)},
						StretchFactor: 2,
					},
				},
			},
			dcl.Composite{
				Layout: dcl.HBox{MarginsZero: true, Spacing: 8},
				Children: []dcl.Widget{
					dcl.Label{AssignTo: &p.info, TextColor: colorMuted},
					dcl.HSpacer{},
					dcl.PushButton{AssignTo: &p.btnPin, Text: "钉出", MinSize: dcl.Size{Width: 72}, OnClicked: p.pinSelected},
					dcl.PushButton{AssignTo: &p.btnCopy, Text: "复制", MinSize: dcl.Size{Width: 72}, OnClicked: p.copySelected},
					dcl.PushButton{AssignTo: &p.btnSave, Text: "另存为", MinSize: dcl.Size{Width: 72}, OnClicked: p.saveSelected},
					dcl.PushButton{AssignTo: &p.btnOpen, Text: "打开所在文件夹", MinSize: dcl.Size{Width: 96}, OnClicked: p.openSelected},
					dcl.PushButton{Text: "清空历史", MinSize: dcl.Size{Width: 84}, OnClicked: p.clearAll},
				},
			},
		},
	}
}

// refresh 重新读取历史目录：尽量保持原来选中的那张，选不回来就选最新的一张。
func (p *historyPage) refresh() {
	if p.tv == nil || p.info == nil {
		return
	}
	var items []historyItem
	dir, err := capture.HistoryDir()
	if err == nil {
		files := capture.HistoryFiles(dir)
		for i := len(files) - 1; i >= 0; i-- {
			items = append(items, readHistoryItem(files[i]))
		}
	}
	keep := p.previewPath
	p.model.items = items
	p.model.PublishRowsReset()

	switch {
	case p.app.settings.ShotHistoryOff:
		p.info.SetText(fmt.Sprintf("截图历史已在「截图设置」里关闭，这里是之前留下的 %d 张。", len(items)))
	case err != nil:
		p.info.SetText(err.Error())
	default:
		p.info.SetText(fmt.Sprintf("共 %d 张，只留最近 %d 张，双击一张钉到桌面。", len(items), capture.HistoryKeep))
	}
	if len(items) == 0 {
		// previewSeq 也要往前推：后台可能还在读清空前选中的那张，读完不能再把它显示出来。
		p.previewPath = ""
		p.previewSeq++
		p.setPreview(nil)
		p.syncButtons()
		return
	}
	idx := 0
	for i, it := range items {
		if it.path == keep {
			idx = i
			break
		}
	}
	_ = p.tv.SetCurrentIndex(idx)
	// 选中的下标没变时（例如新截图插到最上面）不会触发选中变化，这里主动更新一次预览。
	p.selectionChanged()
}

// current 返回选中的那张。
func (p *historyPage) current() (historyItem, bool) {
	if p.tv == nil {
		return historyItem{}, false
	}
	i := p.tv.CurrentIndex()
	if i < 0 || i >= len(p.model.items) {
		return historyItem{}, false
	}
	return p.model.items[i], true
}

// syncButtons 选中一张时才能钉出、复制、另存为、打开所在文件夹。
func (p *historyPage) syncButtons() {
	if p.btnPin == nil || p.btnCopy == nil || p.btnSave == nil || p.btnOpen == nil {
		// 列表在按钮之前创建，创建时就可能触发选中变化。
		return
	}
	_, ok := p.current()
	for _, b := range []*walk.PushButton{p.btnPin, p.btnCopy, p.btnSave, p.btnOpen} {
		b.SetEnabled(ok)
	}
}

// selectionChanged 在后台读取选中的那张并缩小成预览，读完再换到界面上。
func (p *historyPage) selectionChanged() {
	p.syncButtons()
	it, ok := p.current()
	if !ok || it.path == p.previewPath || p.view == nil {
		return
	}
	p.previewPath = it.path
	p.previewSeq++
	seq, path := p.previewSeq, it.path
	go func() {
		var thumb *image.RGBA
		_ = crashlog.Guard("预览历史截图", func() error {
			img, err := capture.LoadPNG(path)
			if err != nil {
				return err
			}
			thumb = shrinkImage(img, historyPreviewMax)
			return nil
		})
		safeSynchronize(p.app.mw, func() {
			if seq == p.previewSeq {
				p.setPreview(thumb)
			}
		})
	}()
}

// setPreview 换上新的预览图，img 为空时清空；按窗口 DPI 生成位图，小图按原始像素显示。
func (p *historyPage) setPreview(img *image.RGBA) {
	var bmp *walk.Bitmap
	if img != nil {
		if b, err := walk.NewBitmapFromImageForDPI(img, p.app.mw.DPI()); err == nil {
			bmp = b
		}
	}
	if bmp != nil {
		_ = p.view.SetImage(bmp)
	} else {
		_ = p.view.SetImage(nil)
	}
	if p.bmp != nil {
		p.bmp.Dispose()
	}
	p.bmp = bmp
}

// load 读出选中那张的完整图片，失败时提示。
func (p *historyPage) load() (*image.RGBA, historyItem, bool) {
	it, ok := p.current()
	if !ok {
		return nil, it, false
	}
	img, err := capture.LoadPNG(it.path)
	if err != nil {
		errorBox(p.app.mw, "读取历史截图失败："+err.Error())
		return nil, it, false
	}
	return img, it, true
}

// pinSelected 把选中的那张钉到桌面上（双击一行也是）。
func (p *historyPage) pinSelected() {
	if img, _, ok := p.load(); ok {
		p.app.pinHistoryImage(img)
	}
}

// copySelected 把选中的那张复制到剪贴板。
func (p *historyPage) copySelected() {
	if img, _, ok := p.load(); ok {
		p.app.copyImage(img, false)
	}
}

// saveSelected 把选中的那张另存为 PNG。
func (p *historyPage) saveSelected() {
	if img, _, ok := p.load(); ok {
		p.app.saveImageAs(img)
	}
}

// openSelected 在资源管理器里选中这张的文件。
func (p *historyPage) openSelected() {
	if it, ok := p.current(); ok {
		selectInExplorer(it.path)
	}
}

// clearAll 确认后删掉全部历史截图。
func (p *historyPage) clearAll() {
	n := len(p.model.items)
	if n == 0 {
		return
	}
	if !confirmBox(p.app.mw, fmt.Sprintf("删掉全部 %d 张历史截图吗？\n\n删掉后不能恢复。", n)) {
		return
	}
	dir, err := capture.HistoryDir()
	if err == nil {
		err = capture.ClearHistory(dir)
	}
	if err != nil {
		errorBox(p.app.mw, "删除历史截图失败："+err.Error())
	}
	p.refresh()
}

// shrinkImage 把图片按整数倍缩小到最长边不超过 maxSide，每个输出像素取对应方块的平均色；本来就不大时原样返回。
func shrinkImage(img *image.RGBA, maxSide int) *image.RGBA {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	k := (max(w, h) + maxSide - 1) / maxSide
	if k <= 1 {
		return img
	}
	out := image.NewRGBA(image.Rect(0, 0, max(1, w/k), max(1, h/k)))
	n := uint32(k * k)
	for oy := range out.Rect.Dy() {
		for ox := range out.Rect.Dx() {
			var sum [4]uint32
			for y := oy * k; y < oy*k+k; y++ {
				row := img.Pix[(y)*img.Stride+ox*k*4:]
				for x := range k {
					for c := range 4 {
						sum[c] += uint32(row[x*4+c])
					}
				}
			}
			i := oy*out.Stride + ox*4
			for c := range 4 {
				out.Pix[i+c] = uint8(sum[c] / n)
			}
		}
	}
	return out
}
