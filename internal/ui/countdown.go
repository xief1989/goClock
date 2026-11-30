package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lxn/walk"
	dcl "github.com/lxn/walk/declarative"

	"goclock/internal/scheduler"
)

// 倒计时提醒：托盘里点一下「10 分钟后提醒我」，不用建闹钟。只放在内存里，不写进 alarms.json，退出程序即作废。

// countdownIDPrefix 是倒计时在待确认队列里的标识前缀，用来与闹钟的标识区分开。
const countdownIDPrefix = "countdown-"

// countdownMaxWait 是两次检查之间最长的等待：计时器按单调时钟走，电脑睡眠时不计时，
// 每隔一段时间按墙上时间核对一次，唤醒后最多晚这么久弹出。
const countdownMaxWait = 30 * time.Second

// countdownPresets 是托盘子菜单里的快捷时长（分钟）。
var countdownPresets = []int{5, 10, 15, 30, 60}

// countdown 是一个进行中的倒计时。
type countdown struct {
	id      string
	minutes int
	// text 是提醒内容，为空时用「倒计时 N 分钟到了」。
	text string
	// ack 表示到点后必须手动关闭。
	ack bool
	// set、due 是设置时刻与到点时刻，都去掉了单调时钟读数，按墙上时间比较。
	set time.Time
	due time.Time
}

// title 返回弹窗标题。
func (c *countdown) title() string {
	if c.text != "" {
		return c.text
	}
	return "倒计时 " + formatMinutes(c.minutes) + "到了"
}

// message 返回弹窗正文。
func (c *countdown) message() string {
	return fmt.Sprintf("%s 设置的 %s倒计时", c.set.Format("15:04"), formatMinutes(c.minutes))
}

// menuText 返回托盘子菜单里显示的文字，例如「14:25 到点 · 看构建结果」。
func (c *countdown) menuText() string {
	label := c.text
	if label == "" {
		label = formatMinutes(c.minutes) + "倒计时"
	}
	// 菜单文字里的 & 会被当成快捷键标记，要写成 && 才能原样显示。
	return c.due.Format("15:04") + " 到点 · " + strings.ReplaceAll(label, "&", "&&")
}

// countdownList 保存进行中的倒计时，按到点时间排序。只在界面线程上使用。
type countdownList struct {
	items []*countdown
	seq   int
}

// add 新增一个倒计时并返回它。
func (l *countdownList) add(now time.Time, minutes int, text string, ack bool) *countdown {
	l.seq++
	now = now.Round(0)
	c := &countdown{
		id:      countdownIDPrefix + strconv.Itoa(l.seq),
		minutes: minutes,
		text:    strings.TrimSpace(text),
		ack:     ack,
		set:     now,
		due:     now.Add(time.Duration(minutes) * time.Minute),
	}
	l.items = append(l.items, c)
	slices.SortStableFunc(l.items, func(a, b *countdown) int { return a.due.Compare(b.due) })
	return c
}

// cancel 取消指定的倒计时。
func (l *countdownList) cancel(id string) {
	l.items = slices.DeleteFunc(l.items, func(c *countdown) bool { return c.id == id })
}

// takeDue 取出所有已经到点的倒计时。
func (l *countdownList) takeDue(now time.Time) []*countdown {
	now = now.Round(0)
	n := 0
	for n < len(l.items) && !now.Before(l.items[n].due) {
		n++
	}
	due := slices.Clone(l.items[:n])
	l.items = slices.Delete(l.items, 0, n)
	return due
}

// next 返回最早到点的倒计时。
func (l *countdownList) next() (*countdown, bool) {
	if len(l.items) == 0 {
		return nil, false
	}
	return l.items[0], true
}

// isCountdownID 判断待确认队列里的标识是不是倒计时。
func isCountdownID(id string) bool {
	return strings.HasPrefix(id, countdownIDPrefix)
}

// formatMinutes 把分钟数写成「10 分钟」「1 小时」「1 小时 30 分钟」。
func formatMinutes(m int) string {
	h, mm := m/60, m%60
	switch {
	case h == 0:
		return fmt.Sprintf("%d 分钟", mm)
	case mm == 0:
		return fmt.Sprintf("%d 小时", h)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", h, mm)
}

// buildCountdownMenu 创建托盘里的「倒计时提醒」子菜单：快捷时长、自定义，以及进行中的倒计时（点击可取消）。
func (a *App) buildCountdownMenu() (*walk.Action, error) {
	menu, err := walk.NewMenu()
	if err != nil {
		return nil, err
	}
	for _, m := range countdownPresets {
		act := walk.NewAction()
		act.SetText(formatMinutes(m) + "后提醒")
		act.Triggered().Attach(func() { a.startCountdown(m, "", true) })
		if err := menu.Actions().Add(act); err != nil {
			return nil, err
		}
	}
	custom := walk.NewAction()
	custom.SetText("自定义…")
	custom.Triggered().Attach(a.customCountdown)
	if err := menu.Actions().Add(custom); err != nil {
		return nil, err
	}
	a.countdownMenu = menu
	act := walk.NewMenuAction(menu)
	act.SetText("倒计时提醒")
	return act, nil
}

// startCountdown 开始一个倒计时。
func (a *App) startCountdown(minutes int, text string, ack bool) {
	a.countdowns.add(time.Now(), minutes, text, ack)
	a.countdownChanged()
}

// customCountdown 打开主窗口的「倒计时」页签，光标放进时长框，托盘子菜单的「自定义…」走这里。
func (a *App) customCountdown() {
	a.showTab(tabCountdown)
	if a.cdPage.minutes != nil {
		a.cdPage.minutes.SetFocus()
	}
}

// cancelCountdown 确认后取消一个进行中的倒计时。
func (a *App) cancelCountdown(c *countdown) {
	if !confirmBox(a.mw, fmt.Sprintf("取消这个倒计时吗？\n\n%s（%s 到点）", c.title(), c.due.Format("15:04"))) {
		return
	}
	a.countdowns.cancel(c.id)
	a.countdownChanged()
}

// countdownChanged 在倒计时增删后刷新托盘子菜单、悬停提示与页签上的列表，并重新安排下一次检查。
func (a *App) countdownChanged() {
	a.refreshCountdownMenu()
	a.updateTrayTip()
	a.cdPage.reload()
	a.armCountdown()
}

// refreshCountdownMenu 把子菜单末尾的「进行中」部分换成当前的倒计时列表。
func (a *App) refreshCountdownMenu() {
	if a.countdownMenu == nil {
		return
	}
	acts := a.countdownMenu.Actions()
	for _, act := range a.countdownItems {
		_ = acts.Remove(act)
	}
	a.countdownItems = a.countdownItems[:0]
	if len(a.countdowns.items) == 0 {
		return
	}
	add := func(act *walk.Action) {
		if acts.Add(act) == nil {
			a.countdownItems = append(a.countdownItems, act)
		}
	}
	add(walk.NewSeparatorAction())
	for _, c := range a.countdowns.items {
		act := walk.NewAction()
		act.SetText(c.menuText())
		act.Triggered().Attach(func() { a.cancelCountdown(c) })
		add(act)
	}
}

// armCountdown 安排下一次检查：最早的倒计时到点时，最长不超过 countdownMaxWait。没有倒计时就不安排。
func (a *App) armCountdown() {
	if a.countdownTimer != nil {
		a.countdownTimer.Stop()
		a.countdownTimer = nil
	}
	c, ok := a.countdowns.next()
	if !ok {
		return
	}
	// due 不带单调时钟读数，time.Until 按墙上时间计算，睡眠过后也算得对。
	wait := min(max(time.Until(c.due), 0), countdownMaxWait)
	a.countdownTimer = time.AfterFunc(wait, func() { safeSynchronize(a.mw, a.countdownStep) })
}

// countdownStep 弹出所有到点的倒计时，再安排下一次检查。
func (a *App) countdownStep() {
	if a.quitting.Load() {
		return
	}
	due := a.countdowns.takeDue(time.Now())
	for _, c := range due {
		a.fire(scheduler.Event{
			ID:         c.id,
			Title:      c.title(),
			Message:    c.message(),
			RequireAck: c.ack,
			At:         time.Now(),
			Fired:      true,
		})
	}
	if len(due) > 0 {
		a.refreshCountdownMenu()
		a.updateTrayTip()
		a.cdPage.reload()
	}
	a.armCountdown()
}

// ---------- 主窗口的「倒计时」页签 ----------

// countdownTickInterval 是页签上「剩余」一列的刷新间隔。
const countdownTickInterval = time.Second

// countdownModel 是进行中倒计时的表格数据，直接读 countdownList，按到点先后排列。
type countdownModel struct {
	walk.TableModelBase
	list *countdownList
}

// RowCount 返回表格行数。
func (m *countdownModel) RowCount() int {
	return len(m.list.items)
}

// Value 返回单元格要展示的内容。
func (m *countdownModel) Value(row, col int) interface{} {
	if row < 0 || row >= len(m.list.items) {
		return ""
	}
	c := m.list.items[row]
	switch col {
	case 0:
		return c.due.Format("15:04:05")
	case 1:
		return formatRemain(time.Until(c.due))
	case 2:
		return formatMinutes(c.minutes)
	case 3:
		if c.ack {
			return "需确认"
		}
		return "—"
	case 4:
		if c.text == "" {
			return "—"
		}
		return c.text
	}
	return ""
}

// formatRemain 把剩余时间写成 mm:ss，满一小时写成 h:mm:ss，已经过点写成 00:00。
// 按整秒向上取整：还剩 0.4 秒时显示 00:01，不会提前显示 00:00。
func formatRemain(d time.Duration) string {
	s := int((max(d, 0) + time.Second - 1) / time.Second)
	h, m, sec := s/3600, s%3600/60, s%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%02d:%02d", m, sec)
}

// countdownPage 是主窗口的「倒计时」页签。
type countdownPage struct {
	app       *App
	model     *countdownModel
	minutes   *walk.NumberEdit
	text      *walk.LineEdit
	ack       *walk.CheckBox
	tv        *walk.TableView
	btnCancel *walk.PushButton
	// ticking 表示每秒刷新剩余时间的计时已经在跑。
	ticking bool
}

// countdownTabPage 生成「倒计时」页签：快捷时长、自定义时长与内容、进行中的列表。
func (a *App) countdownTabPage() dcl.TabPage {
	p := a.cdPage
	quick := make([]dcl.Widget, 0, len(countdownPresets)+1)
	for _, m := range countdownPresets {
		quick = append(quick, dcl.PushButton{
			Text:      formatMinutes(m),
			MinSize:   dcl.Size{Width: 84},
			OnClicked: func() { a.startCountdown(m, "", true) },
		})
	}
	quick = append(quick, dcl.HSpacer{})
	return dcl.TabPage{
		Title:  "倒计时",
		Layout: dcl.VBox{Margins: dcl.Margins{Left: 8, Top: 8, Right: 8, Bottom: 6}, Spacing: 8},
		Children: []dcl.Widget{
			dcl.GroupBox{
				Title:    "快速开始（到点后必须手动关闭）",
				Layout:   dcl.HBox{Spacing: 6},
				Children: quick,
			},
			dcl.GroupBox{
				Title:  "自定义",
				Layout: dcl.HBox{Spacing: 8},
				Children: []dcl.Widget{
					dcl.Label{Text: "时长"},
					dcl.NumberEdit{
						AssignTo:           &p.minutes,
						Decimals:           0,
						MinValue:           1,
						MaxValue:           1440,
						Value:              10.0,
						Suffix:             " 分钟",
						SpinButtonsVisible: true,
						MinSize:            dcl.Size{Width: 110},
						MaxSize:            dcl.Size{Width: 110},
					},
					dcl.Label{Text: "提醒内容"},
					dcl.LineEdit{
						AssignTo:  &p.text,
						MaxLength: 60,
						CueBanner: "可以不填，例如：看构建结果",
					},
					dcl.CheckBox{
						AssignTo:    &p.ack,
						Text:        "必须手动关闭",
						ToolTipText: fmt.Sprintf("没点掉的话，每隔 %d 分钟再提醒一次", int(nagInterval.Minutes())),
						Checked:     true,
					},
					dcl.PushButton{Text: "开始", MinSize: dcl.Size{Width: 84}, OnClicked: p.start},
				},
			},
			dcl.Label{Text: "进行中"},
			dcl.TableView{
				AssignTo:              &p.tv,
				Model:                 p.model,
				AlternatingRowBG:      true,
				LastColumnStretched:   true,
				OnCurrentIndexChanged: p.syncButtons,
				Columns: []dcl.TableViewColumn{
					{Title: "到点时间", Width: 90, Alignment: dcl.AlignCenter},
					{Title: "剩余", Width: 80, Alignment: dcl.AlignCenter},
					{Title: "时长", Width: 120},
					{Title: "关闭方式", Width: 80, Alignment: dcl.AlignCenter},
					{Title: "提醒内容"},
				},
			},
			dcl.Composite{
				Layout: dcl.HBox{MarginsZero: true, Spacing: 8},
				Children: []dcl.Widget{
					dcl.Label{Text: "倒计时只保存在内存里，退出程序后不再提醒；托盘菜单「倒计时提醒」里也能直接开始。", TextColor: colorMuted},
					dcl.HSpacer{},
					dcl.PushButton{
						AssignTo:  &p.btnCancel,
						Text:      "取消倒计时",
						Enabled:   false,
						MinSize:   dcl.Size{Width: 96},
						OnClicked: p.cancelSelected,
					},
				},
			},
		},
	}
}

// start 按自定义的时长与内容开始一个倒计时，开始后清空内容框。
func (p *countdownPage) start() {
	minutes := int(p.minutes.Value())
	if minutes < 1 {
		return
	}
	p.app.startCountdown(minutes, p.text.Text(), p.ack.Checked())
	p.text.SetText("")
}

// reload 在倒计时增删、到点后刷新列表；正显示在这个页签上时开始每秒刷新剩余时间。
func (p *countdownPage) reload() {
	if p.tv == nil {
		// 托盘菜单比主窗口的页签先可用的话，页签还没建好。
		return
	}
	p.model.PublishRowsReset()
	p.syncButtons()
	if p.app.onTab(tabCountdown) {
		p.startTick()
	}
}

// syncButtons 选中一行时才能取消。
func (p *countdownPage) syncButtons() {
	if p.tv == nil || p.btnCancel == nil {
		// 表格在按钮之前创建，创建时就可能触发选中行变化。
		return
	}
	i := p.tv.CurrentIndex()
	p.btnCancel.SetEnabled(i >= 0 && i < len(p.model.list.items))
}

// cancelSelected 取消选中的倒计时。点的是页签上明确的按钮，不再二次确认。
func (p *countdownPage) cancelSelected() {
	i := p.tv.CurrentIndex()
	if i < 0 || i >= len(p.model.list.items) {
		return
	}
	p.app.countdowns.cancel(p.model.list.items[i].id)
	p.app.countdownChanged()
}

// startTick 安排下一次刷新剩余时间，已经在跑就不重复安排。
func (p *countdownPage) startTick() {
	if p.ticking {
		return
	}
	p.ticking = true
	time.AfterFunc(countdownTickInterval, func() { safeSynchronize(p.app.mw, p.tick) })
}

// tick 刷新「剩余」一列；离开这个页签、窗口隐藏或没有倒计时了就停下，回到页签时由 reload 重新开始。
func (p *countdownPage) tick() {
	p.ticking = false
	n := len(p.model.list.items)
	if n == 0 || !p.app.onTab(tabCountdown) {
		return
	}
	p.model.PublishRowsChanged(0, n-1)
	p.startTick()
}
