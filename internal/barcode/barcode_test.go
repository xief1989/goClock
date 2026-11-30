package barcode

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/oned"
)

// canvas 返回一张浅灰底的大图，模拟截图里码周围的界面。
func canvas(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Rect, image.NewUniform(color.RGBA{0xF3, 0xF4, 0xF6, 0xFF}), image.Point{}, draw.Src)
	return img
}

// paste 把 src 贴到 dst 的 at 处。
func paste(dst *image.RGBA, src image.Image, at image.Point) {
	draw.Draw(dst, src.Bounds().Sub(src.Bounds().Min).Add(at), src, src.Bounds().Min, draw.Src)
}

// want 断言识别结果里有指定的码。
func want(t *testing.T, codes []Code, format, text string) {
	t.Helper()
	for _, c := range codes {
		if c.Format == format && c.Text == text {
			return
		}
	}
	t.Errorf("没有识别出 %s「%s」，实际：%+v", format, text, codes)
}

func TestQRRoundTripInScreenshot(t *testing.T) {
	url := "http://10.9.232.129:5173/#/wap/index?lang=zh"
	qr, err := EncodeQR(url, 200)
	if err != nil {
		t.Fatal(err)
	}
	cn, err := EncodeQR("万得兰 GoClock 助手", 160)
	if err != nil {
		t.Fatal(err)
	}
	img := canvas(900, 500)
	paste(img, qr, image.Pt(80, 120))
	paste(img, cn, image.Pt(560, 200))

	codes, err := Decode(img)
	if err != nil {
		t.Fatal(err)
	}
	want(t, codes, "QR 码", url)
	want(t, codes, "QR 码", "万得兰 GoClock 助手")
	if len(codes) != 2 {
		t.Errorf("应恰好识别出 2 个码，实际 %+v", codes)
	}
}

func TestTinyQRNeedsUpscale(t *testing.T) {
	// 每个模块只有 1 像素，原图认不出，放大 2 倍后应能认出。
	qr, err := EncodeQR("GC-001", 1)
	if err != nil {
		t.Fatal(err)
	}
	img := canvas(200, 120)
	paste(img, qr, image.Pt(40, 30))
	codes, err := Decode(img)
	if err != nil {
		t.Fatal(err)
	}
	want(t, codes, "QR 码", "GC-001")
}

// linear 用 gozxing 的编码器画一个一维码，高 60 像素，每个窄条 2 像素宽。
func linear(t *testing.T, w gozxing.Writer, format gozxing.BarcodeFormat, text string) image.Image {
	t.Helper()
	m, err := w.Encode(text, format, 0, 60, nil)
	if err != nil {
		t.Fatalf("生成 %v 失败：%v", format, err)
	}
	img := image.NewGray(image.Rect(0, 0, m.GetWidth()*2, m.GetHeight()))
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			if m.Get(x/2, y) {
				img.SetGray(x, y, color.Gray{0})
			} else {
				img.SetGray(x, y, color.Gray{0xFF})
			}
		}
	}
	return img
}

func TestLinearBarcodes(t *testing.T) {
	cases := []struct {
		writer gozxing.Writer
		format gozxing.BarcodeFormat
		text   string
		name   string
	}{
		{oned.NewCode128Writer(), gozxing.BarcodeFormat_CODE_128, "WL-20261130-0001", "Code 128"},
		{oned.NewEAN13Writer(), gozxing.BarcodeFormat_EAN_13, "4006381333931", "EAN-13"},
		{oned.NewCode39Writer(), gozxing.BarcodeFormat_CODE_39, "PART42", "Code 39"},
	}
	for _, c := range cases {
		img := canvas(700, 220)
		paste(img, linear(t, c.writer, c.format, c.text), image.Pt(60, 70))
		codes, err := Decode(img)
		if err != nil {
			t.Fatal(err)
		}
		want(t, codes, c.name, c.text)
	}
}

func TestNoCodes(t *testing.T) {
	img := canvas(400, 300)
	draw.Draw(img, image.Rect(50, 50, 350, 80), image.NewUniform(color.Black), image.Point{}, draw.Src)
	codes, err := Decode(img)
	if err != nil || len(codes) != 0 {
		t.Errorf("没有码的图不应识别出东西：%+v %v", codes, err)
	}
}

// TestRealScreenshotNoFalsePositive 用一张真实的界面截图检查不会把文字误认成条码。
// 设置 GOCLOCK_TEXT_IMAGE 指向一张不含码、满是文字的 PNG 时才运行。
func TestRealScreenshotNoFalsePositive(t *testing.T) {
	path := os.Getenv("GOCLOCK_TEXT_IMAGE")
	if path == "" {
		t.Skip("未设置 GOCLOCK_TEXT_IMAGE")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := Decode(img)
	if err != nil || len(codes) != 0 {
		t.Errorf("界面截图不应识别出码：%+v %v", codes, err)
	}
}
