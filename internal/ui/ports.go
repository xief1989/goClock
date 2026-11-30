package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lxn/walk"
	dcl "github.com/lxn/walk/declarative"

	"goclock/internal/netstat"
)

// portsRefreshDelay 是结束进程后等它真正退出、再刷新列表的时间。
const portsRefreshDelay = 400 * time.Millisecond

// portsPage 是主窗口的「端口占用」页签：列出正在监听的端口及所属进程，可以结束进程。
type portsPage struct {
	app    *App
	filter *walk.LineEdit
	tv     *walk.TableView
	status *walk.Label
	model  *portModel

	btnKill *walk.PushButton
	btnOpen *walk.PushButton
	btnQR   *walk.PushButton
}

// portModel 是端口表格的数据：all 是全部端口，rows 是筛选后显示的部分。
type portModel struct {
	walk.TableModelBase
	all  []netstat.Listener
	rows []netstat.Listener
}

// RowCount 返回表格行数。
func (m *portModel) RowCount() int {
	return len(m.rows)
}

// Value 返回单元格要展示的内容。
func (m *portModel) Value(row, col int) interface{} {
	if row < 0 || row >= len(m.rows) {
		return ""
	}
	l := m.rows[row]
	switch col {
	case 0:
		return l.Proto
	case 1:
		return l.Addr.String()
	case 2:
		return strconv.Itoa(int(l.Port))
	case 3:
		return strconv.Itoa(int(l.PID))
	case 4:
		return l.Process
	case 5:
		return l.Path
	}
	return ""
}

// apply 按筛选词刷新显示的行：纯数字按端口号前缀或 PID 匹配，其他按进程名包含匹配（不分大小写）。
func (m *portModel) apply(keyword string) {
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	m.rows = m.rows[:0]
	_, numErr := strconv.Atoi(keyword)
	for _, l := range m.all {
		switch {
		case keyword == "":
		case numErr == nil:
			if !strings.HasPrefix(strconv.Itoa(int(l.Port)), keyword) && strconv.Itoa(int(l.PID)) != keyword {
				continue
			}
		case !strings.Contains(strings.ToLower(l.Process), keyword):
			continue
		}
		m.rows = append(m.rows, l)
	}
	m.PublishRowsReset()
}

// portsTabPage 生成「端口占用」页签，切到这个页签时自动刷新（见 App.onTabChanged）。
func (a *App) portsTabPage() dcl.TabPage {
	p := a.portsPage
	return dcl.TabPage{
		Title:  "端口占用",
		Layout: dcl.VBox{Margins: dcl.Margins{Left: 8, Top: 8, Right: 8, Bottom: 6}, Spacing: 6},
		Children: []dcl.Widget{
			dcl.Composite{
				Layout: dcl.HBox{MarginsZero: true, Spacing: 8},
				Children: []dcl.Widget{
					dcl.Label{Text: "筛选"},
					dcl.LineEdit{
						AssignTo:      &p.filter,
						CueBanner:     "端口号、PID 或进程名，例如 5173、node",
						MaxSize:       dcl.Size{Width: 300},
						OnTextChanged: p.applyFilter,
					},
					dcl.HSpacer{},
					dcl.Label{AssignTo: &p.status, TextColor: colorMuted},
				},
			},
			dcl.TableView{
				AssignTo:              &p.tv,
				Model:                 p.model,
				AlternatingRowBG:      true,
				LastColumnStretched:   true,
				OnCurrentIndexChanged: p.syncButtons,
				Columns: []dcl.TableViewColumn{
					{Title: "协议", Width: 50, Alignment: dcl.AlignCenter},
					{Title: "地址", Width: 150},
					{Title: "端口", Width: 64, Alignment: dcl.AlignFar},
					{Title: "PID", Width: 64, Alignment: dcl.AlignFar},
					{Title: "进程", Width: 150},
					{Title: "程序路径"},
				},
			},
			dcl.Composite{
				Layout: dcl.HBox{MarginsZero: true, Spacing: 8},
				Children: []dcl.Widget{
					dcl.Label{Text: "只列出正在监听的 TCP 端口与已绑定的 UDP 端口。", TextColor: colorMuted},
					dcl.HSpacer{},
					dcl.PushButton{Text: "刷新", MinSize: dcl.Size{Width: 84}, OnClicked: p.refresh},
					dcl.PushButton{AssignTo: &p.btnQR, Text: "生成二维码", MinSize: dcl.Size{Width: 96}, OnClicked: p.makeQR},
					dcl.PushButton{AssignTo: &p.btnOpen, Text: "打开文件位置", MinSize: dcl.Size{Width: 96}, OnClicked: p.openLocation},
					dcl.PushButton{AssignTo: &p.btnKill, Text: "结束进程", MinSize: dcl.Size{Width: 84}, OnClicked: p.kill},
				},
			},
		},
	}
}

// refresh 重新读取端口表，保留当前的筛选词。
func (p *portsPage) refresh() {
	if p.status == nil {
		return
	}
	ls, err := netstat.Listeners()
	if err != nil {
		p.status.SetText("读取失败：" + err.Error())
		return
	}
	p.model.all = ls
	p.applyFilter()
}

// applyFilter 按输入框里的筛选词刷新表格。
func (p *portsPage) applyFilter() {
	if p.filter == nil || p.status == nil {
		// 创建页签的过程中控件还没全部就位时也会触发变化事件。
		return
	}
	p.model.apply(p.filter.Text())
	if len(p.model.rows) == len(p.model.all) {
		p.status.SetText(fmt.Sprintf("共 %d 个", len(p.model.all)))
	} else {
		p.status.SetText(fmt.Sprintf("共 %d 个，显示 %d 个", len(p.model.all), len(p.model.rows)))
	}
	p.syncButtons()
}

// current 返回选中的一行。
func (p *portsPage) current() (netstat.Listener, bool) {
	i := p.tv.CurrentIndex()
	if i < 0 || i >= len(p.model.rows) {
		return netstat.Listener{}, false
	}
	return p.model.rows[i], true
}

// syncButtons 按选中的行启用按钮：系统进程不能结束，拿不到路径就打不开位置，只有 TCP 能生成访问地址。
func (p *portsPage) syncButtons() {
	if p.tv == nil || p.btnKill == nil || p.btnOpen == nil || p.btnQR == nil {
		// 表格在按钮之前创建，创建时就可能触发选中行变化。
		return
	}
	l, ok := p.current()
	p.btnKill.SetEnabled(ok && !netstat.IsSystem(l.PID))
	p.btnOpen.SetEnabled(ok && l.Path != "")
	p.btnQR.SetEnabled(ok && l.Proto == "TCP")
}

// kill 确认后结束选中行的进程，稍等片刻再刷新列表。
func (p *portsPage) kill() {
	l, ok := p.current()
	if !ok {
		return
	}
	msg := fmt.Sprintf("结束 %s（PID %d）吗？\n\n它正在占用 %s %d 端口，程序里没保存的内容会丢失。", l.Process, l.PID, l.Proto, l.Port)
	if !confirmBox(p.app.mw, msg) {
		return
	}
	if err := netstat.Kill(l.PID); err != nil {
		errorBox(p.app.mw, err.Error())
		return
	}
	p.status.SetText(fmt.Sprintf("已结束 %s（PID %d）", l.Process, l.PID))
	time.AfterFunc(portsRefreshDelay, func() {
		safeSynchronize(p.app.mw, p.refresh)
	})
}

// openLocation 在资源管理器里选中选中行的程序文件。
func (p *portsPage) openLocation() {
	if l, ok := p.current(); ok && l.Path != "" {
		selectInExplorer(l.Path)
	}
}

// makeQR 用选中的端口拼出本机访问地址，切到二维码页签生成（那边会把 localhost 换成局域网 IP）。
func (p *portsPage) makeQR() {
	if l, ok := p.current(); ok && l.Proto == "TCP" {
		p.app.openQRCode(fmt.Sprintf("http://localhost:%d/", l.Port))
	}
}
