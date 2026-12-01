package ui

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lxn/walk"
	dcl "github.com/lxn/walk/declarative"
	"github.com/lxn/win"

	"goclock/internal/alarm"
	"goclock/internal/autostart"
	"goclock/internal/hotkey"
	"goclock/internal/scheduler"
	"goclock/internal/storage"
)

// App 把托盘、管理窗口、提醒弹窗与调度器组装在一起。
type App struct {
	store  *storage.Store
	sched  *scheduler.Scheduler
	alarms []*alarm.Alarm

	// firstRun 表示本次是首次启动（尚无配置文件），此时直接打开管理窗口。
	firstRun bool

	mw     *walk.MainWindow
	tv     *walk.TableView
	model  *alarmModel
	ni     *walk.NotifyIcon
	toasts *toastManager

	// pending 保存开启了「必须手动关闭」的提醒中，还没被用户点掉的那些。
	pending *reminderQueue

	autoCheck  *walk.CheckBox
	autoAction *walk.Action

	// settingsStore 与 settings 是程序级设置（截图热键、保存目录等），与闹钟数据分开存放。
	settingsStore *storage.SettingsStore
	settings      storage.Settings
	// settingsErr 是启动时读取设置失败的原因，托盘建好后提示一次。
	settingsErr string

	// hotkeys 管理全局热键，shotHotkeyID 为 0 表示截图热键当前没有生效，hotkeyErr 是没生效的原因。
	hotkeys      *hotkey.Manager
	shotHotkeyID int32
	hotkeyErr    string

	// 截图相关的窗口：同一时间最多一个遮罩、一个长截图会话或一个录屏，钉图、长图预览与识别窗口可以有多个。
	overlay     *shotOverlay
	long        *longShot
	recording   *recordSession
	pins        map[*pinWindow]struct{}
	viewers     map[*longViewer]struct{}
	textWindows map[*textWindow]struct{}
	pickers     map[*pickerWindow]struct{}
	// tabs 是主窗口的页签；下面几个是各个工具页签的控件与状态，在 buildWindow 里创建。
	tabs      *walk.TabWidget
	cdPage    *countdownPage
	histPage  *historyPage
	clipPage  *clipDecodePage
	qrPage    *qrPage
	portsPage *portsPage
	// balloonTarget 是最近一条托盘提示对应的文件，点击提示时在资源管理器里选中它。
	balloonTarget string
	// ocr 管理高精度识别引擎的下载、加载与释放。
	ocr *ocrEngines

	shotAction       *walk.Action
	stopRecordAction *walk.Action
	hotkeyEdit       *walk.LineEdit
	hotkeyStatus     *walk.Label
	saveDirEdit      *walk.LineEdit
	autoSaveCheck    *walk.CheckBox
	historyCheck     *walk.CheckBox
	fpsCombo         *walk.ComboBox
	cursorCheck      *walk.CheckBox
	targetCombo      *walk.ComboBox
	apiKeyEdit       *walk.LineEdit
	apiKeyStatus     *walk.Label
	proxyEdit        *walk.LineEdit
	ocrCombo         *walk.ComboBox
	ocrStatus        *walk.Label

	// countdowns 是进行中的倒计时；countdownMenu 是托盘里的倒计时子菜单，countdownItems 是其中列出倒计时的那几项；
	// countdownTimer 负责到点检查。都只在界面线程上使用。
	countdowns     countdownList
	countdownMenu  *walk.Menu
	countdownItems []*walk.Action
	countdownTimer *time.Timer

	// quitting 用于区分「用户关闭窗口」与「真正退出程序」。
	// 后台协程会读它，所以用原子变量。
	quitting atomic.Bool
}

// NewApp 创建应用实例并加载已保存的闹钟。
func NewApp() (*App, error) {
	store, err := storage.New()
	if err != nil {
		return nil, err
	}
	firstRun := store.IsFirstRun()
	list, err := store.Load()
	if err != nil {
		return nil, err
	}

	settingsStore, err := storage.NewSettingsStore()
	if err != nil {
		return nil, err
	}
	// 设置文件坏了不影响闹钟，按默认设置启动，托盘建好后再提示。
	settings, settingsErr := settingsStore.Load()

	a := &App{
		store:         store,
		alarms:        list,
		toasts:        &toastManager{},
		pending:       newReminderQueue(),
		firstRun:      firstRun,
		settingsStore: settingsStore,
		settings:      settings,
		pins:          map[*pinWindow]struct{}{},
		viewers:       map[*longViewer]struct{}{},
		textWindows:   map[*textWindow]struct{}{},
		pickers:       map[*pickerWindow]struct{}{},
		ocr:           &ocrEngines{},
	}
	if settingsErr != nil {
		a.settingsErr = settingsErr.Error()
	}
	a.ocr.onDownloaded = func() { safeSynchronize(a.mw, a.refreshOCRStatus) }
	a.toasts.onClosed = a.onToastClosed
	a.cdPage = &countdownPage{app: a, model: &countdownModel{list: &a.countdowns}}
	a.histPage = &historyPage{app: a, model: &historyModel{}}
	a.clipPage = &clipDecodePage{}
	a.qrPage = &qrPage{app: a, addrs: lanAddrs()}
	a.portsPage = &portsPage{app: a, model: &portModel{}}
	a.model = &alarmModel{
		items:    list,
		nextAt:   a.nextAt,
		onToggle: a.toggleAlarm,
	}
	return a, nil
}

// Run 构建界面并进入消息循环，窗口退出后返回。
func (a *App) Run() error {
	if err := a.buildWindow(); err != nil {
		return err
	}
	if err := a.buildTray(); err != nil {
		return err
	}
	if a.settingsErr != "" {
		a.ni.ShowWarning("设置文件读取失败", a.settingsErr+"。已按默认设置启动。")
	}
	a.initHotkeys()

	a.sched = scheduler.New(a.onSchedulerEvent)
	a.sched.SetAlarms(a.alarms)
	a.sched.Start()
	defer a.sched.Stop()

	// 首次启动时打开管理窗口，让用户知道程序装在哪；
	// 之后（包括开机自启）都只驻留托盘，不打扰用户。
	if a.firstRun {
		a.save()
		a.showManager()
	} else {
		a.mw.SetVisible(false)
	}

	// 每分钟刷新一次列表，让「下次提醒」列保持最新。
	go a.refreshLoop()
	// 轮询等待确认的提醒，到点就再弹一次。
	go a.nagLoop()

	a.mw.Run()
	return nil
}

// Activate 让管理窗口显示到前台，可在任意协程调用。
func (a *App) Activate() {
	if a.mw == nil {
		return
	}
	safeSynchronize(a.mw, a.showManager)
}

// buildWindow 创建闹钟管理窗口，窗口创建后保持隐藏。
func (a *App) buildWindow() error {
	var btnAdd, btnEdit, btnDelete, btnTest *walk.PushButton

	err := (dcl.MainWindow{
		AssignTo: &a.mw,
		Title:    appName,
		Icon:     iconProperty(),
		Font:     dcl.Font{Family: uiFontFamily, PointSize: 9},
		MinSize:  dcl.Size{Width: 760, Height: 480},
		Size:     dcl.Size{Width: 960, Height: 640},
		Layout:   dcl.VBox{Margins: dcl.Margins{Left: 10, Top: 10, Right: 10, Bottom: 8}, Spacing: 8},
		Children: []dcl.Widget{
			dcl.TabWidget{
				AssignTo:              &a.tabs,
				OnCurrentIndexChanged: a.onTabChanged,
				Pages: []dcl.TabPage{
					{
						Title:  "闹钟",
						Layout: dcl.VBox{Margins: dcl.Margins{Left: 8, Top: 8, Right: 8, Bottom: 6}, Spacing: 8},
						Children: []dcl.Widget{
							dcl.Composite{
								Layout: dcl.HBox{MarginsZero: true, Spacing: 6},
								Children: []dcl.Widget{
									dcl.PushButton{
										AssignTo:  &btnAdd,
										Text:      "新增",
										MinSize:   dcl.Size{Width: 78},
										OnClicked: a.addAlarm,
									},
									dcl.PushButton{
										AssignTo:  &btnEdit,
										Text:      "编辑",
										MinSize:   dcl.Size{Width: 78},
										OnClicked: a.editSelected,
									},
									dcl.PushButton{
										AssignTo:  &btnDelete,
										Text:      "删除",
										MinSize:   dcl.Size{Width: 78},
										OnClicked: a.deleteSelected,
									},
									dcl.PushButton{
										AssignTo:  &btnTest,
										Text:      "预览弹窗",
										MinSize:   dcl.Size{Width: 88},
										OnClicked: a.previewSelected,
									},
									dcl.HSpacer{},
									dcl.CheckBox{
										AssignTo:         &a.autoCheck,
										Text:             "开机自动启动",
										Checked:          autostart.Enabled(),
										OnCheckedChanged: a.autostartChanged,
									},
								},
							},
							dcl.TableView{
								AssignTo:            &a.tv,
								Model:               a.model,
								CheckBoxes:          true,
								AlternatingRowBG:    true,
								MultiSelection:      false,
								LastColumnStretched: true,
								OnItemActivated:     a.editSelected,
								Columns: []dcl.TableViewColumn{
									{Title: "提醒标题", Width: 160},
									{Title: "循环方式", Width: 170},
									{Title: "时间", Width: 70, Alignment: dcl.AlignCenter},
									{Title: "关闭方式", Width: 76, Alignment: dcl.AlignCenter},
									{Title: "下次提醒", Width: 150},
									{Title: "上次提醒", Width: 150},
									{Title: "提醒内容"},
								},
							},
							dcl.Composite{
								Layout: dcl.HBox{MarginsZero: true, Spacing: 8},
								Children: []dcl.Widget{
									dcl.Label{
										Text:      "勾选左侧方框可快速启停；关闭本窗口后程序继续在托盘运行。",
										TextColor: colorMuted,
									},
									dcl.HSpacer{},
									dcl.PushButton{
										Text:      "隐藏到托盘",
										MinSize:   dcl.Size{Width: 96},
										OnClicked: func() { a.mw.SetVisible(false) },
									},
								},
							},
						},
					},
					a.countdownTabPage(),
					a.historyTabPage(),
					a.clipTabPage(),
					a.qrTabPage(),
					a.portsTabPage(),
					a.shotSettingsPage(),
				},
			},
		},
	}).Create()
	if err != nil {
		return fmt.Errorf("创建管理窗口失败：%w", err)
	}

	// 弹窗的倒计时协程只向主窗口投递任务，因此这里把主窗口交给弹窗管理器。
	a.toasts.host = a.mw

	// 点击窗口的关闭按钮时只隐藏窗口，程序继续驻留托盘。
	a.mw.Closing().Attach(func(canceled *bool, reason walk.CloseReason) {
		if !a.quitting.Load() {
			*canceled = true
			a.mw.SetVisible(false)
		}
	})

	return nil
}

// buildTray 创建托盘图标与右键菜单。
func (a *App) buildTray() error {
	ni, err := walk.NewNotifyIcon(a.mw)
	if err != nil {
		return fmt.Errorf("创建托盘图标失败：%w", err)
	}
	a.ni = ni

	if ic := appIcon(); ic != nil {
		ni.SetIcon(ic)
	}
	ni.SetToolTip(appName)

	// 左键单击托盘图标直接打开管理窗口。
	ni.MouseUp().Attach(func(x, y int, button walk.MouseButton) {
		if button == walk.LeftButton {
			a.showManager()
		}
	})

	openAction := walk.NewAction()
	openAction.SetText("打开主窗口")
	openAction.Triggered().Attach(a.showManager)
	if err := ni.ContextMenu().Actions().Add(openAction); err != nil {
		return err
	}

	addAction := walk.NewAction()
	addAction.SetText("新增提醒")
	addAction.Triggered().Attach(a.addAlarm)
	if err := ni.ContextMenu().Actions().Add(addAction); err != nil {
		return err
	}

	countdownAction, err := a.buildCountdownMenu()
	if err != nil {
		return fmt.Errorf("创建倒计时菜单失败：%w", err)
	}
	if err := ni.ContextMenu().Actions().Add(countdownAction); err != nil {
		return err
	}

	// 菜单文字里的热键由 refreshHotkeyUI 补上。
	a.shotAction = walk.NewAction()
	a.shotAction.SetText("截图")
	a.shotAction.Triggered().Attach(a.startShotFromMenu)
	if err := ni.ContextMenu().Actions().Add(a.shotAction); err != nil {
		return err
	}

	historyAction, err := a.buildHistoryMenu()
	if err != nil {
		return fmt.Errorf("创建截图历史菜单失败：%w", err)
	}
	if err := ni.ContextMenu().Actions().Add(historyAction); err != nil {
		return err
	}

	translateAction := walk.NewAction()
	translateAction.SetText("文本翻译")
	translateAction.Triggered().Attach(a.openTranslateFromTray)
	if err := ni.ContextMenu().Actions().Add(translateAction); err != nil {
		return err
	}

	clipAction := walk.NewAction()
	clipAction.SetText("剪贴板解析")
	clipAction.Triggered().Attach(a.openClipDecode)
	if err := ni.ContextMenu().Actions().Add(clipAction); err != nil {
		return err
	}

	qrAction := walk.NewAction()
	qrAction.SetText("生成二维码")
	qrAction.Triggered().Attach(a.openQRCodeFromTray)
	if err := ni.ContextMenu().Actions().Add(qrAction); err != nil {
		return err
	}

	portsAction := walk.NewAction()
	portsAction.SetText("端口占用")
	portsAction.Triggered().Attach(func() { a.showTab(tabPorts) })
	if err := ni.ContextMenu().Actions().Add(portsAction); err != nil {
		return err
	}

	// 只在录屏期间显示。
	a.stopRecordAction = walk.NewAction()
	a.stopRecordAction.SetText("停止录屏并保存")
	a.stopRecordAction.SetVisible(false)
	a.stopRecordAction.Triggered().Attach(a.stopRecording)
	if err := ni.ContextMenu().Actions().Add(a.stopRecordAction); err != nil {
		return err
	}
	ni.MessageClicked().Attach(a.onBalloonClicked)

	if err := ni.ContextMenu().Actions().Add(walk.NewSeparatorAction()); err != nil {
		return err
	}

	a.autoAction = walk.NewAction()
	a.autoAction.SetText("开机自动启动")
	a.autoAction.SetCheckable(true)
	a.autoAction.SetChecked(autostart.Enabled())
	a.autoAction.Triggered().Attach(func() {
		a.setAutostart(a.autoAction.Checked())
	})
	if err := ni.ContextMenu().Actions().Add(a.autoAction); err != nil {
		return err
	}

	if err := ni.ContextMenu().Actions().Add(walk.NewSeparatorAction()); err != nil {
		return err
	}

	quitAction := walk.NewAction()
	quitAction.SetText("退出")
	quitAction.Triggered().Attach(a.quitFromTray)
	if err := ni.ContextMenu().Actions().Add(quitAction); err != nil {
		return err
	}

	return ni.SetVisible(true)
}

// 主窗口页签的顺序，与 buildWindow 里 Pages 的顺序一致。
const (
	tabAlarms = iota
	tabCountdown
	tabHistory
	tabClipDecode
	tabQR
	tabPorts
	tabSettings
)

// showManager 显示主窗口并置于最前，停在上次看的页签，并刷新这个页签的内容。
func (a *App) showManager() {
	a.model.refresh()
	a.mw.SetVisible(true)
	hwnd := a.mw.Handle()
	if win.IsIconic(hwnd) {
		win.ShowWindow(hwnd, win.SW_RESTORE)
	}
	win.SetForegroundWindow(hwnd)
	a.onTabChanged()
}

// showTab 显示主窗口并切到第 i 个页签，托盘菜单与截图结果都从这里进入各个工具。
func (a *App) showTab(i int) {
	if a.tabs != nil && a.tabs.CurrentIndex() != i {
		// 窗口隐藏时切页签不会刷新内容（见 onTabChanged），由下面的 showManager 统一刷新一次。
		_ = a.tabs.SetCurrentIndex(i)
	}
	a.showManager()
}

// onTabChanged 在切换页签或显示主窗口时刷新当前页签：端口表、历史列表要重新读，倒计时开始每秒刷新剩余时间。
// 窗口隐藏时什么也不做。
func (a *App) onTabChanged() {
	if a.tabs == nil || !a.mw.Visible() {
		return
	}
	switch a.tabs.CurrentIndex() {
	case tabCountdown:
		a.cdPage.reload()
	case tabHistory:
		a.histPage.refresh()
	case tabQR:
		a.qrPage.activate()
	case tabPorts:
		a.portsPage.refresh()
	}
}

// onTab 判断主窗口是否正显示在第 i 个页签上。
func (a *App) onTab(i int) bool {
	return a.tabs != nil && a.mw.Visible() && a.tabs.CurrentIndex() == i
}

// quitFromTray 响应托盘菜单的「退出」：还有倒计时没到点时先确认，它们只在内存里，退出就没了。
func (a *App) quitFromTray() {
	if n := len(a.countdowns.items); n > 0 &&
		!confirmBox(a.mw, fmt.Sprintf("还有 %d 个倒计时没到点，退出后不会再提醒。确定退出吗？", n)) {
		return
	}
	a.quit()
}

// quit 退出程序。
func (a *App) quit() {
	a.quitting.Store(true)
	if a.sched != nil {
		a.sched.Stop()
	}
	if a.countdownTimer != nil {
		a.countdownTimer.Stop()
	}
	a.pending.Clear()
	a.toasts.CloseAll()
	a.closeShots()
	a.ocr.close()
	if a.hotkeys != nil {
		a.hotkeys.Close()
	}
	if a.ni != nil {
		a.ni.Dispose()
	}
	a.mw.Close()
	// walk 的消息循环只在处理完一条消息后才检查主窗口还在不在；托盘菜单的「退出」是在 GetMessage 内部执行的，
	// 窗口全销毁后不会再有消息进来，循环就一直卡在 GetMessage 里，进程不退、单实例锁也不释放。投递退出消息让它返回。
	walk.App().Exit(0)
}

// refreshLoop 定时刷新列表中的相对时间显示。
func (a *App) refreshLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		if a.quitting.Load() {
			return
		}
		safeSynchronize(a.mw, func() {
			if a.mw.Visible() {
				a.model.refresh()
			}
		})
	}
}

// nextAt 查询闹钟的下次触发时间。
func (a *App) nextAt(id string) (time.Time, bool) {
	if a.sched == nil {
		return time.Time{}, false
	}
	return a.sched.NextAt(id)
}

// selected 返回列表中当前选中的闹钟。
func (a *App) selected() *alarm.Alarm {
	idx := a.tv.CurrentIndex()
	if idx < 0 || idx >= len(a.alarms) {
		return nil
	}
	return a.alarms[idx]
}

// addAlarm 新增一条闹钟。
func (a *App) addAlarm() {
	a.showManager()
	item := alarm.New()
	if !RunAlarmEditor(a.mw, item, "新增提醒") {
		return
	}
	a.alarms = append(a.alarms, item)
	a.applyChanges()
	a.tv.SetCurrentIndex(len(a.alarms) - 1)
}

// editSelected 编辑当前选中的闹钟。
func (a *App) editSelected() {
	item := a.selected()
	if item == nil {
		errorBox(a.mw, "请先在列表中选择一条提醒。")
		return
	}
	draft := item.Clone()
	if !RunAlarmEditor(a.mw, draft, "编辑提醒") {
		return
	}
	*item = *draft
	a.applyChanges()
}

// deleteSelected 删除当前选中的闹钟。
func (a *App) deleteSelected() {
	item := a.selected()
	if item == nil {
		errorBox(a.mw, "请先在列表中选择一条提醒。")
		return
	}
	if !confirmBox(a.mw, "确定要删除「"+item.Title+"」吗？") {
		return
	}
	idx := a.tv.CurrentIndex()
	a.alarms = append(a.alarms[:idx], a.alarms[idx+1:]...)
	a.applyChanges()
}

// previewSelected 立即弹出一次选中闹钟的提醒，用于确认效果。
func (a *App) previewSelected() {
	item := a.selected()
	if item == nil {
		errorBox(a.mw, "请先在列表中选择一条提醒。")
		return
	}
	// 预览不进入待确认队列，因此这里不带 AlarmID。
	a.toasts.Show(toastRequest{
		Title:      item.Title,
		Message:    item.Message,
		FiredAt:    time.Now(),
		RequireAck: item.RequireAck,
	})
}

// toggleAlarm 启停闹钟，由列表中的复选框触发。
func (a *App) toggleAlarm(item *alarm.Alarm, enabled bool) {
	if item.Enabled == enabled {
		return
	}
	item.Enabled = enabled
	if enabled {
		// 已经过期的一次性提醒无法再启用，直接告知用户。
		if _, ok := item.Next(time.Now()); !ok {
			item.Enabled = false
			errorBox(a.mw, "这条提醒的时间点已经过去了，请修改后再启用。")
		}
	}
	a.applyChanges()
}

// applyChanges 保存闹钟、刷新调度与界面，任何增删改之后都应调用。
func (a *App) applyChanges() {
	a.model.setItems(a.alarms)
	a.sched.SetAlarms(a.alarms)
	a.prunePending()
	a.save()
	a.model.refresh()
}

// prunePending 清掉已被删除、停用，或关闭了「必须手动关闭」的闹钟留下的待确认提醒。
func (a *App) prunePending() {
	alive := make(map[string]bool, len(a.alarms))
	for _, item := range a.alarms {
		if item.Enabled && item.RequireAck {
			alive[item.ID] = true
		}
	}
	// 倒计时不在闹钟列表里，它的待确认记录一直留到用户点掉为止。
	for _, id := range a.pending.IDs() {
		if isCountdownID(id) {
			alive[id] = true
		}
	}
	a.pending.Retain(alive)
	a.updateTrayTip()
}

// save 持久化闹钟列表。
func (a *App) save() {
	if err := a.store.Save(a.alarms); err != nil {
		errorBox(a.mw, err.Error())
	}
}

// onSchedulerEvent 处理调度器事件，切回界面线程后更新数据与界面。
func (a *App) onSchedulerEvent(ev scheduler.Event) {
	safeSynchronize(a.mw, func() {
		for _, item := range a.alarms {
			if item.ID != ev.ID {
				continue
			}
			if ev.Fired {
				item.LastFire = ev.At
			}
			if ev.Expired {
				item.Enabled = false
			}
			break
		}
		if ev.Fired {
			a.fire(ev)
		}
		a.save()
		a.model.refresh()
	})
}

// fire 弹出一条到点的提醒。
// 开启了「必须手动关闭」的提醒会登记进待确认队列，直到用户点掉为止。
func (a *App) fire(ev scheduler.Event) {
	req := toastRequest{
		AlarmID:    ev.ID,
		Title:      ev.Title,
		Message:    ev.Message,
		FiredAt:    ev.At,
		Attempt:    1,
		RequireAck: ev.RequireAck,
	}
	if ev.RequireAck {
		item := a.pending.Fire(ev.ID, ev.Title, ev.Message, ev.At)
		req.Attempt = item.Attempt
	} else {
		// 不需要确认的提醒不进队列，弹窗关闭后就结束了。
		req.AlarmID = ""
	}
	a.toasts.Show(req)
	a.updateTrayTip()
}

// onToastClosed 在弹窗关闭时被调用，决定这条提醒是就此结束还是稍后再来。
func (a *App) onToastClosed(alarmID string, acknowledged bool) {
	if acknowledged {
		a.pending.Ack(alarmID)
	} else {
		a.pending.Hide(alarmID, time.Now().Add(nagInterval))
	}
	a.updateTrayTip()
}

// nagLoop 定时检查待确认的提醒，到点后重新弹出。
func (a *App) nagLoop() {
	ticker := time.NewTicker(nagCheckInterval)
	defer ticker.Stop()
	for range ticker.C {
		if a.quitting.Load() {
			return
		}
		safeSynchronize(a.mw, a.nagStep)
	}
}

// nagStep 在界面线程上重弹所有到点的待确认提醒。
func (a *App) nagStep() {
	due := a.pending.TakeDue(time.Now())
	if len(due) == 0 {
		return
	}
	for _, item := range due {
		a.toasts.Show(toastRequest{
			AlarmID:    item.AlarmID,
			Title:      item.Title,
			Message:    item.Message,
			FiredAt:    item.FiredAt,
			Attempt:    item.Attempt,
			RequireAck: true,
		})
	}
	a.updateTrayTip()
}

// updateTrayTip 把待确认的提醒条数与最近一个倒计时反映到托盘图标的悬停提示上。
func (a *App) updateTrayTip() {
	if a.ni == nil {
		return
	}
	var parts []string
	if n := a.pending.Len(); n > 0 {
		parts = append(parts, fmt.Sprintf("%d 条提醒待确认", n))
	}
	if c, ok := a.countdowns.next(); ok {
		parts = append(parts, "倒计时 "+c.due.Format("15:04")+" 到点")
	}
	tip := appName
	if len(parts) > 0 {
		tip += "（" + strings.Join(parts, "，") + "）"
	}
	a.ni.SetToolTip(tip)
}

// autostartChanged 响应管理窗口中的开机自启复选框。
func (a *App) autostartChanged() {
	a.setAutostart(a.autoCheck.Checked())
}

// setAutostart 开启或关闭开机自启，并让两处入口的状态保持一致。
func (a *App) setAutostart(enable bool) {
	if err := autostart.Set(enable); err != nil {
		errorBox(a.mw, err.Error())
	}
	actual := autostart.Enabled()
	if a.autoCheck != nil && a.autoCheck.Checked() != actual {
		a.autoCheck.SetChecked(actual)
	}
	if a.autoAction != nil && a.autoAction.Checked() != actual {
		a.autoAction.SetChecked(actual)
	}
}
