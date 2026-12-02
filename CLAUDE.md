# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## 项目定位

GoClock 助手：常驻托盘的 Windows 桌面工具，Go 1.26 + lxn/walk，纯 Win32 调用，**不用 CGO**。
起点是静默闹钟，后来加了截图（标注、钉图、长截图、OCR、翻译、录 MP4 / GIF、截图历史）和一组开发小工具（倒计时、剪贴板解析、二维码、端口占用）。

功能说明、逐文件的代码结构、各项设计取舍都写在 `README.md`（以中文版为准，`README.en.md` 是英文版）。本文件只记 README 里没有、但改代码时要知道的事。

这是个人仓库，不是 Wonderland 的 .NET / Vue 框架：全局 CLAUDE.md 里 SqlSugar、i18n、「换行一律 CRLF」这类条款在这里不适用；中文注释、先出方案再改代码的习惯照旧。

## 常用命令

在仓库根目录用 PowerShell 执行：

```powershell
go build -ldflags="-H windowsgui -s -w" -o GoClock.exe .   # 日常编译
.\build.ps1                                                # 只有改了 app.manifest 或图标，才需要它重新生成 rsrc.syso
go vet ./...
gofmt -l .
go test ./...                                              # 全部单测
go test ./internal/ui -run TestCountdown -v                # 单个测试
```

- 用户直接运行仓库里的 `GoClock.exe`，运行中文件被占用。编译前先 `Rename-Item GoClock.exe GoClock.exe~`（Windows 允许给运行中的 exe 改名）。`GoClock.exe~` 不匹配 `.gitignore` 里的 `*.exe`，别提交它。
- 联网、真实录屏、OCR 验收、离屏渲染预览这类测试默认跳过，设了环境变量才跑：
  `GOCLOCK_PREVIEW_DIR`（把提醒卡片、截图标注渲染成 PNG），`GOCLOCK_PADDLE_DIR` / `GOCLOCK_ACC_CHAT` / `GOCLOCK_OCR_IMAGE` / `GOCLOCK_LIVE_DOWNLOAD`（OCR），
  `GOCLOCK_RECORD_TEST`（录屏），`GOCLOCK_NET_TEST`（Google 翻译）。具体用法见 README「代码结构」后半部分。

## 实机点测

- 单实例：再运行一次 `GoClock.exe`，会唤醒已在运行的实例并打开主窗口，新进程随即退出。退出程序用托盘右键菜单里的「退出」。
- 在 Claude 桌面应用里**不要从 shell 直接启动 GoClock.exe**。Claude 应用是 MSIX 包，从它拉起的进程在 `%LOCALAPPDATA%` 下新建的目录，会被重定向到 `%LOCALAPPDATA%\Packages\Claude_*\LocalCache\Local`：程序自己看着一切正常，资源管理器却找不到（截图历史、OCR 模型都踩过）。改用 `explorer.exe D:\work\goClock\GoClock.exe`，交给资源管理器启动。
- 出问题先看 `%APPDATA%\GoClock\crash.log`：每次启动记一行时间和 PID，运行时崩溃会写入调用栈。

## 架构要点

README 已经逐个文件说明了用途，这里只讲需要跨文件看才明白的脉络。

- **一个 App，一个界面线程**：`main.go` 先 `runtime.LockOSThread()`，再检查单实例（`internal/single`，命名互斥体 + 唤醒事件），然后 `ui.NewApp`，最后 `App.Run` 进入 walk 消息循环。
  `internal/ui/app.go` 的 `App` 持有所有东西：托盘菜单、主窗口的 7 个页签（常量 `tabXxx`）、调度器、截图会话、OCR 引擎。
  托盘里的入口统一用 `showTab(i)` 打开主窗口并切到对应页签，切页签时由 `onTabChanged` 通知该页刷新。
- **后台协程回界面线程一律用 `safeSynchronize`**（`ui/common.go`），窗口已销毁就直接跳过。调度器（`internal/scheduler`）持有闹钟的副本，到点后通过回调交给界面线程处理，两边不共享可变状态。
- **panic 会直接带崩整个进程**：walk 的 `Synchronize` 回调和控件事件都不 recover，只有自己写的原生窗口过程 `rawWndProc` 会接住。识别、翻译、保存历史这类后台任务要用 `crashlog.Guard` 包起来，它把 panic 转成错误并记进 crash.log。
- **截图相关的窗口是原生 Win32 窗口**（遮罩、钉图、长截图面板、录屏控制条等，工具函数在 `ui/win32wnd.go`），和 walk 共用同一个消息循环；抓屏和建窗时临时切到「按显示器 DPI 感知 V2」。原因见 README「截图窗口为什么不用 walk 控件」。
- **和界面无关的能力都放在独立的包里，并配有单测**：`capture`（抓屏、剪贴板、长图拼接、截图历史）、`ocr`、`record`、`decode`、`barcode`、`netstat`、`translate` 等，`ui` 包只负责接线。新功能照同样分：算法和系统调用放 `internal/<功能>`，页签放 `ui/<功能>.go`。
- **系统 API 都是手写的最小绑定**（WinRT OCR、ONNX Runtime C API、Media Foundation、GDI+、iphlpapi），不引入 CGO，也不引入对应的第三方 Go 库。包装 `SyscallN`、并把 `uintptr(unsafe.Pointer(&out))` 往下传的函数，必须加 `//go:uintptrescapes`。
- **数据位置**：
  - `%APPDATA%\GoClock`：`alarms.json`、`settings.json`、`crash.log`、图标缓存。
  - `%LOCALAPPDATA%\GoClock`：`history`（截图历史，只留最近 50 张）、`ocr`（高精度识别模型，用到时才下载）。
  - 截图和录屏默认存到「图片\GoClock」，可以在设置页修改。

## walk 的坑（都踩过）

- **退出**：walk 的消息循环每处理完一条消息才检查一次主窗口还在不在，而托盘菜单的回调是在 `GetMessage` 内部执行的，所以只关主窗口，进程不会退出。`App.quit()` 末尾的 `walk.App().Exit(0)` 不能删；以后新加的退出路径，也要投递退出消息。
- **布局**：
  - 一行里只有一个固定宽度的控件时，它会被挤到右边，要用 `leftAligned`（`editor.go`）给它配一个 `HSpacer`。
  - 不带标签的复选框行用 `leftRow`（`settings_page.go`），表单行用 `formRow`（标签宽度是 `labelWidth`）。
  - 只设 `MaxSize` 的输入框会被压窄，要同时设 `MinSize`。
- `Dialog` / `MainWindow` 不设 `Background` 时，`Label` 的 `TextColor` 不生效，会被画成黑色。
- `TableView` 在创建时就可能触发选中变化的回调，那时同一页的其他控件可能还没创建，回调里要先判空。
- 自绘文字（例如提醒卡片）调用 `DrawText` 时要加 `walk.TextNoPrefix`，否则 `&` 会被当成快捷键前缀吞掉。

## 约定

- `.go` 文件用 LF（跟 gofmt 一致），`.md` 文件用 CRLF。仓库设了 `core.autocrlf=true`，用脚本改文件时按文件原来的行尾写回，不要统一成一种。
- 注释、界面文案、提交信息都用中文。界面文案直接写在代码里，没有 i18n。
- 新增或改动用户能看到的功能时，`README.md` 和 `README.en.md` 一起更新（功能列表、操作表、代码结构、数据位置）。
- 直接提交到 `main`，提交信息多为「主题：说明」的形式；推送前先问用户。
