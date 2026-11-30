package ui

import (
	"fmt"
	"image"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lxn/walk"
	dcl "github.com/lxn/walk/declarative"
	"golang.org/x/sys/windows"

	"goclock/internal/barcode"
	"goclock/internal/capture"
	"goclock/internal/crashlog"
	"goclock/internal/netstat"
)

// 二维码：截图里识别二维码 / 条码，以及把文字（多半是本机开发服务器的地址）生成二维码给手机扫。
// 两样都在主窗口的「二维码」页签里：左边生成，右边是最近一次截图识别的结果。

// qrImageSize 是二维码图片的边长（96 DPI 下的像素）。
const qrImageSize = 260

// listenersTTL 是缓存端口表的时间：边打字边重新生成二维码时不必每次都查一遍。
const listenersTTL = 5 * time.Second

// ---------- 识别 ----------

// decodeCodes 在后台识别图片里的码，识别完切到「二维码」页签显示结果；没有码就提示一下。
func (a *App) decodeCodes(img *image.RGBA) {
	go func() {
		var codes []barcode.Code
		err := crashlog.Guard("识别二维码", func() (err error) {
			codes, err = barcode.Decode(img)
			return err
		})
		safeSynchronize(a.mw, func() { a.showCodes(codes, err) })
	}()
}

// showCodes 展示识别结果：认出码就切到「二维码」页签，失败或没有码只弹提示框。
func (a *App) showCodes(codes []barcode.Code, err error) {
	switch {
	case err != nil:
		walk.MsgBox(nil, appName, "识别二维码失败："+err.Error(), walk.MsgBoxIconError|walk.MsgBoxOK|walk.MsgBoxSetForeground)
	case len(codes) == 0:
		walk.MsgBox(nil, appName, "没有识别到二维码或条码。\n\n码太小或太糊时，放大一些再截一次试试；PDF417 条码暂不支持。",
			walk.MsgBoxIconInformation|walk.MsgBoxOK|walk.MsgBoxSetForeground)
	default:
		a.qrPage.showCodes(codes)
		a.showTab(tabQR)
	}
}

// isWebLink 判断内容是不是 http / https 网址。只打开这两种，码里的其他协议（file:、自定义协议）可能启动任意程序。
func isWebLink(s string) bool {
	l := strings.ToLower(s)
	return (strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")) && !strings.ContainsAny(s, " \r\n\t")
}

// openWebLink 用默认浏览器打开网址。
func openWebLink(link string) error {
	if !isWebLink(link) {
		return fmt.Errorf("只能打开 http / https 网址")
	}
	return windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), windows.StringToUTF16Ptr(link), nil, nil, windows.SW_SHOWNORMAL)
}

// ---------- 局域网地址 ----------

// lanAddr 是本机的一个局域网 IPv4 地址。
type lanAddr struct {
	ip   string
	name string
	// virtual 表示是虚拟机、WSL 之类的虚拟网卡，手机一般连不到，排在后面。
	virtual bool
}

// virtualAdapterWords 是虚拟网卡名称里常见的字样。
var virtualAdapterWords = []string{"vmware", "virtualbox", "vethernet", "hyper-v", "wsl", "docker", "loopback", "vmnet"}

// lanAddrs 列出本机已启用网卡的 IPv4 地址（不含回环与 169.254 自动地址），真实网卡在前。
func lanAddrs() []lanAddr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []lanAddr
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		lower := strings.ToLower(ifc.Name)
		virtual := slices.ContainsFunc(virtualAdapterWords, func(w string) bool { return strings.Contains(lower, w) })
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil || ip.IsLinkLocalUnicast() || ip.IsLoopback() {
				continue
			}
			out = append(out, lanAddr{ip: ip.String(), name: ifc.Name, virtual: virtual})
		}
	}
	slices.SortStableFunc(out, func(a, b lanAddr) int {
		switch {
		case a.virtual == b.virtual:
			return 0
		case a.virtual:
			return 1
		}
		return -1
	})
	return out
}

// localHosts 是指向本机、手机上用不了的主机名。
var localHosts = []string{"localhost", "127.0.0.1", "::1", "0.0.0.0"}

// localizeURL 把网址里指向本机的主机名换成局域网 IP，让手机能打开。没写协议的 localhost:5173 这类会补上 http://。
// 返回换好的内容、网址的端口（没写时按协议取 80 / 443）、网址是否指向本机。不是网址时原样返回。
// own 是本机的全部局域网 IP，网址里直接写了它们也算指向本机。
func localizeURL(text, ip string, own []string) (string, uint16, bool) {
	s := strings.TrimSpace(text)
	lower := strings.ToLower(s)
	if !strings.Contains(s, "://") && startsWithLocalHost(lower, own) {
		s, lower = "http://"+s, "http://"+lower
	}
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok || (!strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https")) {
		return text, 0, false
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	authority := rest[:end]
	host, port := authority, ""
	if h, p, err := net.SplitHostPort(authority); err == nil {
		host, port = h, p
	}
	host = strings.Trim(host, "[]")
	isLocal := slices.Contains(localHosts, strings.ToLower(host))
	if !isLocal && !slices.Contains(own, host) {
		return text, 0, false
	}
	portNum := uint16(80)
	if strings.EqualFold(scheme, "https") {
		portNum = 443
	}
	if n, err := strconv.ParseUint(port, 10, 16); err == nil {
		portNum = uint16(n)
	}
	if isLocal && ip != "" {
		host = ip
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	}
	return scheme + "://" + host + rest[end:], portNum, true
}

// startsWithLocalHost 判断没写协议的文字是不是以本机地址开头，例如 localhost:5173/abc、127.0.0.1:8080。
func startsWithLocalHost(lower string, own []string) bool {
	for _, h := range append(slices.Clone(localHosts), own...) {
		if h == "::1" {
			h = "[::1]"
		}
		if rest, ok := strings.CutPrefix(lower, h); ok && (rest == "" || strings.ContainsRune(":/?#", rune(rest[0]))) {
			return true
		}
	}
	return false
}

// ---------- 主窗口的「二维码」页签 ----------

// qrPage 是主窗口的「二维码」页签。
type qrPage struct {
	app *App

	// 左边：生成二维码。
	input   *walk.LineEdit
	ipCombo *walk.ComboBox
	view    *walk.ImageView
	final   *walk.LineEdit
	note    *walk.Label
	addrs   []lanAddr
	img     *image.RGBA
	bmp     *walk.Bitmap

	listeners   []netstat.Listener
	listenersAt time.Time

	// 右边：最近一次截图识别的结果。
	codesTitle *walk.Label
	codesView  *walk.TextEdit
	btnCopy    *walk.PushButton
	btnLink    *walk.PushButton
	texts      []string
	link       string
}

// openQRCodeFromTray 从托盘进入「生成二维码」：剪贴板里有文字就拿第一行来生成。
func (a *App) openQRCodeFromTray() {
	text, _ := walk.Clipboard().Text()
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			text = line
			break
		}
	}
	a.openQRCode(strings.TrimSpace(text))
}

// openQRCode 切到「二维码」页签并生成 text 的二维码，端口占用页签的「生成二维码」也走这里。
func (a *App) openQRCode(text string) {
	a.qrPage.setText(text)
	a.showTab(tabQR)
}

// addrNames 返回下拉框里显示的地址名称。
func (p *qrPage) addrNames() []string {
	names := make([]string, len(p.addrs))
	for i, ad := range p.addrs {
		names[i] = ad.ip + "（" + ad.name + "）"
	}
	return names
}

// qrTabPage 生成「二维码」页签：左边生成，右边识别结果。
func (a *App) qrTabPage() dcl.TabPage {
	p := a.qrPage
	return dcl.TabPage{
		Title:  "二维码",
		Layout: dcl.HBox{Margins: dcl.Margins{Left: 8, Top: 8, Right: 8, Bottom: 6}, Spacing: 10},
		Children: []dcl.Widget{
			dcl.GroupBox{
				Title:  "生成二维码",
				Layout: dcl.VBox{Spacing: 6},
				Children: []dcl.Widget{
					formRow("内容", dcl.LineEdit{
						AssignTo:      &p.input,
						CueBanner:     "网址或文字，例如 http://localhost:5173/",
						OnTextChanged: p.regenerate,
					}),
					formRow("本机地址", leftAligned(dcl.ComboBox{
						AssignTo:              &p.ipCombo,
						Model:                 p.addrNames(),
						CurrentIndex:          0,
						MinSize:               dcl.Size{Width: 260},
						OnCurrentIndexChanged: p.regenerate,
					})),
					dcl.Label{Text: "网址里的 localhost、127.0.0.1 会换成上面选的局域网地址，手机才能打开。", TextColor: colorMuted},
					dcl.ImageView{
						AssignTo: &p.view,
						Mode:     dcl.ImageViewModeCenter,
						MinSize:  dcl.Size{Width: qrImageSize, Height: qrImageSize},
					},
					formRow("二维码内容", dcl.LineEdit{AssignTo: &p.final, ReadOnly: true}),
					dcl.Label{AssignTo: &p.note, TextColor: colorMuted},
					dcl.Composite{
						Layout: dcl.HBox{MarginsZero: true, Spacing: 8},
						Children: []dcl.Widget{
							dcl.HSpacer{},
							dcl.PushButton{Text: "复制图片", MinSize: dcl.Size{Width: 84}, OnClicked: p.copyImage},
							dcl.PushButton{Text: "保存", MinSize: dcl.Size{Width: 84}, OnClicked: p.save},
						},
					},
				},
			},
			dcl.GroupBox{
				Title: "截图识别结果",
				// 右栏固定宽度：否则里面的提示文字一变长短，两栏就会跟着跳。
				MinSize: dcl.Size{Width: 360},
				MaxSize: dcl.Size{Width: 360},
				Layout:  dcl.VBox{Spacing: 6},
				Children: []dcl.Widget{
					dcl.Label{AssignTo: &p.codesTitle, Text: "截图时点工具栏上的「码」，识别结果会显示在这里。", TextColor: colorMuted},
					dcl.TextEdit{
						AssignTo: &p.codesView,
						ReadOnly: true,
						VScroll:  true,
						Font:     dcl.Font{Family: uiFontFamily, PointSize: 10},
					},
					dcl.Composite{
						Layout: dcl.HBox{MarginsZero: true, Spacing: 8},
						Children: []dcl.Widget{
							dcl.HSpacer{},
							dcl.PushButton{AssignTo: &p.btnLink, Text: "打开链接", Enabled: false, MinSize: dcl.Size{Width: 84}, OnClicked: p.openLink},
							dcl.PushButton{AssignTo: &p.btnCopy, Text: "复制内容", Enabled: false, MinSize: dcl.Size{Width: 84}, OnClicked: p.copyCodes},
						},
					},
				},
			},
		},
	}
}

// activate 在切到这个页签时调用：网卡可能变了（连上 VPN、换了网络），重新列出局域网地址，再按当前内容重新生成。
func (p *qrPage) activate() {
	if p.ipCombo == nil {
		return
	}
	if addrs := lanAddrs(); !slices.Equal(addrs, p.addrs) {
		keep := p.selectedIP()
		p.addrs = addrs
		_ = p.ipCombo.SetModel(p.addrNames())
		idx := 0
		for i, ad := range addrs {
			if ad.ip == keep {
				idx = i
			}
		}
		if len(addrs) > 0 {
			_ = p.ipCombo.SetCurrentIndex(idx)
		}
	}
	p.regenerate()
}

// setText 换上新内容；内容没变时不会触发文字变化事件，主动重新生成一次。
func (p *qrPage) setText(text string) {
	if p.input == nil {
		return
	}
	if p.input.Text() == text {
		p.regenerate()
		return
	}
	p.input.SetText(text)
}

// selectedIP 返回下拉框选中的局域网地址，本机没有局域网地址时返回空串。
func (p *qrPage) selectedIP() string {
	if i := p.ipCombo.CurrentIndex(); i >= 0 && i < len(p.addrs) {
		return p.addrs[i].ip
	}
	return ""
}

// ownIPs 返回本机全部局域网地址。
func (p *qrPage) ownIPs() []string {
	ips := make([]string, len(p.addrs))
	for i, ad := range p.addrs {
		ips[i] = ad.ip
	}
	return ips
}

// regenerate 按当前内容与选中的地址重新生成二维码，并提示手机能不能连上。
func (p *qrPage) regenerate() {
	if p.input == nil || p.ipCombo == nil || p.view == nil || p.final == nil || p.note == nil {
		// 创建页签的过程中控件还没全部就位时也会触发变化事件。
		return
	}
	text := strings.TrimSpace(p.input.Text())
	if text == "" {
		p.setImage(nil)
		p.final.SetText("")
		p.setNote("输入网址或文字后自动生成。", false)
		return
	}
	final, port, local := localizeURL(text, p.selectedIP(), p.ownIPs())
	img, err := barcode.EncodeQR(final, dip(qrImageSize, float64(p.app.mw.DPI())/96))
	if err != nil {
		p.setImage(nil)
		p.final.SetText(final)
		p.setNote("生成失败，内容可能太长了："+err.Error(), true)
		return
	}
	p.setImage(img)
	p.final.SetText(final)
	switch {
	case !local:
		p.setNote("", false)
	case len(p.addrs) == 0:
		p.setNote("本机没有可用的局域网地址，手机连不上。", true)
	default:
		p.setNote(p.reachNote(port))
	}
}

// reachNote 根据端口表判断手机能不能连上本机这个端口，返回提示文字与是否需要醒目显示。
func (p *qrPage) reachNote(port uint16) (string, bool) {
	if time.Since(p.listenersAt) > listenersTTL {
		p.listeners, _ = netstat.Listeners()
		p.listenersAt = time.Now()
	}
	switch netstat.TCPReach(p.listeners, port) {
	case netstat.NotListening:
		return fmt.Sprintf("本机没有程序在监听 %d 端口，先把开发服务器跑起来。", port), true
	case netstat.LoopbackOnly:
		return fmt.Sprintf("端口 %d 只监听了本机（127.0.0.1），手机连不上：Vite 启动时加 --host，dotnet 用 --urls http://0.0.0.0:%d。", port, port), true
	}
	return fmt.Sprintf("端口 %d 可以从局域网访问。手机打不开的话，检查 Windows 防火墙是否放行、手机和电脑是否在同一网络。", port), false
}

// setNote 设置提示，warn 为 true 时用醒目的警告色。
func (p *qrPage) setNote(text string, warn bool) {
	p.note.SetText(text)
	if warn {
		p.note.SetTextColor(colorWarn)
	} else {
		p.note.SetTextColor(colorMuted)
	}
}

// setImage 换上新的二维码图片，img 为空时清空。按窗口 DPI 生成位图，免得系统再缩放一遍把边缘弄糊。
func (p *qrPage) setImage(img *image.RGBA) {
	p.img = img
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

// copyImage 把二维码图片复制到剪贴板。
func (p *qrPage) copyImage() {
	if p.img == nil {
		return
	}
	if err := capture.CopyImage(p.app.mw.Handle(), p.img); err != nil {
		errorBox(p.app.mw, "复制失败："+err.Error())
	}
}

// save 把二维码保存成 PNG。
func (p *qrPage) save() {
	if p.img == nil {
		return
	}
	dir := p.app.saveDir()
	_ = os.MkdirAll(dir, 0o755)
	dlg := walk.FileDialog{
		Title:          "保存二维码",
		Filter:         "PNG 图片 (*.png)|*.png",
		FilePath:       filepath.Join(dir, "二维码_"+time.Now().Format("20060102_150405")+".png"),
		InitialDirPath: dir,
	}
	ok, err := dlg.ShowSave(p.app.mw)
	if err != nil || !ok {
		return
	}
	path := dlg.FilePath
	if !strings.EqualFold(filepath.Ext(path), ".png") {
		path += ".png"
	}
	if err := capture.SavePNG(p.img, path); err != nil {
		errorBox(p.app.mw, "保存失败："+err.Error())
	}
}

// showCodes 把识别出的码列在右边：每个码一段，先写码型再写内容；内容是网址时可以直接打开第一个。
func (p *qrPage) showCodes(codes []barcode.Code) {
	if p.codesView == nil {
		return
	}
	var blocks []string
	p.texts, p.link = p.texts[:0], ""
	for _, c := range codes {
		blocks = append(blocks, c.Format+"\n"+c.Text)
		p.texts = append(p.texts, c.Text)
		if p.link == "" && isWebLink(c.Text) {
			p.link = c.Text
		}
	}
	p.codesTitle.SetText(fmt.Sprintf("%s 识别到 %d 个码", time.Now().Format("15:04:05"), len(codes)))
	setEditText(p.codesView, strings.Join(blocks, "\n\n"))
	p.btnCopy.SetEnabled(len(p.texts) > 0)
	p.btnLink.SetEnabled(p.link != "")
	if p.link != "" {
		p.btnLink.SetToolTipText(p.link)
	}
}

// copyCodes 把识别出的内容复制到剪贴板，多个码之间换行。
func (p *qrPage) copyCodes() {
	if len(p.texts) == 0 {
		return
	}
	if err := walk.Clipboard().SetText(strings.Join(p.texts, "\r\n")); err != nil {
		errorBox(p.app.mw, "复制失败："+err.Error())
	}
}

// openLink 用默认浏览器打开识别出的第一个网址。
func (p *qrPage) openLink() {
	if err := openWebLink(p.link); err != nil {
		errorBox(p.app.mw, "打开链接失败："+err.Error())
	}
}
