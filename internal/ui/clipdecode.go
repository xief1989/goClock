package ui

import (
	"strings"
	"time"

	"github.com/lxn/walk"
	dcl "github.com/lxn/walk/declarative"

	"goclock/internal/decode"
)

// monoFontFamily 是显示 JSON、十六进制等需要对齐的内容所用的等宽字体，中文由系统自动回退到雅黑。
const monoFontFamily = "Consolas"

// clipDecodePage 是主窗口的「剪贴板解析」页签：自动识别 JWT、时间、JSON、Base64 并显示解码结果。
type clipDecodePage struct {
	src    *walk.TextEdit
	dst    *walk.TextEdit
	kind   *walk.ComboBox
	status *walk.Label
}

// openClipDecode 从托盘进入「剪贴板解析」：把剪贴板里的文字放进原文框并解析，再切到这个页签。
func (a *App) openClipDecode() {
	text, _ := walk.Clipboard().Text()
	a.clipPage.load(text)
	a.showTab(tabClipDecode)
}

// clipTabPage 生成「剪贴板解析」页签。切到这个页签时不自动读剪贴板，免得覆盖正在改的原文。
func (a *App) clipTabPage() dcl.TabPage {
	p := a.clipPage
	kinds := make([]string, len(decode.Kinds))
	for i, k := range decode.Kinds {
		kinds[i] = k.String()
	}
	return dcl.TabPage{
		Title:  "剪贴板解析",
		Layout: dcl.VBox{Margins: dcl.Margins{Left: 8, Top: 8, Right: 8, Bottom: 6}, Spacing: 6},
		Children: []dcl.Widget{
			dcl.Composite{
				Layout: dcl.HBox{MarginsZero: true, Spacing: 8},
				Children: []dcl.Widget{
					dcl.Label{Text: "原文（可以修改）"},
					dcl.HSpacer{},
					dcl.PushButton{
						Text:    "读取剪贴板",
						MinSize: dcl.Size{Width: 96},
						OnClicked: func() {
							text, _ := walk.Clipboard().Text()
							p.load(text)
						},
					},
					dcl.Label{Text: "类型"},
					dcl.ComboBox{
						AssignTo:              &p.kind,
						Model:                 kinds,
						CurrentIndex:          0,
						MinSize:               dcl.Size{Width: 90},
						OnCurrentIndexChanged: p.parse,
					},
				},
			},
			dcl.TextEdit{
				AssignTo:      &p.src,
				VScroll:       true,
				Font:          dcl.Font{Family: monoFontFamily, PointSize: 10},
				MinSize:       dcl.Size{Height: 90},
				MaxSize:       dcl.Size{Height: 160},
				OnTextChanged: p.parse,
			},
			dcl.Label{AssignTo: &p.status, TextColor: colorMuted},
			dcl.TextEdit{
				AssignTo: &p.dst,
				ReadOnly: true,
				VScroll:  true,
				HScroll:  true,
				Font:     dcl.Font{Family: monoFontFamily, PointSize: 10},
				MinSize:  dcl.Size{Height: 200},
			},
			dcl.Composite{
				Layout: dcl.HBox{MarginsZero: true, Spacing: 8},
				Children: []dcl.Widget{
					dcl.Label{Text: "解析在本机完成，不联网。复制一段内容后点托盘「剪贴板解析」，会直接读进来。", TextColor: colorMuted},
					dcl.HSpacer{},
					dcl.PushButton{Text: "复制结果", MinSize: dcl.Size{Width: 84}, OnClicked: p.copyResult},
				},
			},
		},
	}
}

// load 把文字放进原文框，类型切回「自动」并解析。
func (p *clipDecodePage) load(text string) {
	if p.src == nil || p.kind == nil {
		return
	}
	p.kind.SetCurrentIndex(0)
	setEditText(p.src, strings.TrimSpace(text))
	p.parse()
}

// parse 按选中的类型解析原文框里的内容，结果或失败原因放进下方的结果框。
func (p *clipDecodePage) parse() {
	if p.src == nil || p.dst == nil || p.kind == nil || p.status == nil {
		// 创建页签的过程中控件还没全部就位时也会触发变化事件。
		return
	}
	text := getEditText(p.src)
	if strings.TrimSpace(text) == "" {
		p.status.SetText("把 JWT、时间戳、JSON 或 Base64 粘贴到上面，或点「读取剪贴板」。")
		setEditText(p.dst, "")
		return
	}
	kind := decode.KindAuto
	if i := p.kind.CurrentIndex(); i >= 0 && i < len(decode.Kinds) {
		kind = decode.Kinds[i]
	}
	res, err := decode.Parse(kind, text, time.Now())
	if err != nil {
		p.status.SetText("解析不了")
		setEditText(p.dst, err.Error())
		return
	}
	if kind == decode.KindAuto {
		p.status.SetText("自动识别为 " + res.Kind.String())
	} else {
		p.status.SetText("按 " + res.Kind.String() + " 解析")
	}
	setEditText(p.dst, res.Text)
}

// copyResult 把结果框的内容复制到剪贴板。
func (p *clipDecodePage) copyResult() {
	text := getEditText(p.dst)
	if strings.TrimSpace(text) == "" {
		return
	}
	if err := walk.Clipboard().SetText(text); err != nil {
		errorBox(nil, "复制失败："+err.Error())
	}
}
