// Package barcode 识别图片里的二维码与条码，并能生成二维码。基于纯 Go 的 ZXing 移植 gozxing。
//
// 支持识别 QR 码（一张图里可以有多个）、Data Matrix、Aztec，以及 Code 128 / 39 / 93、EAN-13 / 8、UPC-A / E、
// ITF、Codabar 这些一维码；gozxing 还没有实现 PDF417。
package barcode

import (
	"errors"
	"image"
	"image/color"
	"image/draw"
	"slices"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/aztec"
	"github.com/makiuchi-d/gozxing/datamatrix"
	multiqr "github.com/makiuchi-d/gozxing/multi/qrcode"
	"github.com/makiuchi-d/gozxing/oned"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// upscaleBelow：原图没认出任何码、且长边小于这个值时，放大 2 倍再试一次。截图里的小码每个模块只有一两个像素，
// 放大后定位图形更容易找到；大图放大太费时间，也没必要。
const upscaleBelow = 1600

// Code 是识别出的一个码。
type Code struct {
	// Format 是码型名称，例如「QR 码」「Code 128」。
	Format string
	Text   string
}

// formatNames 是码型的显示名称。
var formatNames = map[gozxing.BarcodeFormat]string{
	gozxing.BarcodeFormat_QR_CODE:     "QR 码",
	gozxing.BarcodeFormat_DATA_MATRIX: "Data Matrix",
	gozxing.BarcodeFormat_AZTEC:       "Aztec",
	gozxing.BarcodeFormat_CODE_128:    "Code 128",
	gozxing.BarcodeFormat_CODE_39:     "Code 39",
	gozxing.BarcodeFormat_CODE_93:     "Code 93",
	gozxing.BarcodeFormat_EAN_13:      "EAN-13",
	gozxing.BarcodeFormat_EAN_8:       "EAN-8",
	gozxing.BarcodeFormat_UPC_A:       "UPC-A",
	gozxing.BarcodeFormat_UPC_E:       "UPC-E",
	gozxing.BarcodeFormat_ITF:         "ITF",
	gozxing.BarcodeFormat_CODABAR:     "Codabar",
}

// Decode 识别图片里的码：QR 码一次全部找出，其他码型每种找一个。原图一个都没认出时放大 2 倍再试。
// 没有码时返回空切片，不算错误。
func Decode(img image.Image) ([]Code, error) {
	codes, err := decodeOnce(img)
	if err != nil || len(codes) > 0 {
		return codes, err
	}
	if b := img.Bounds(); max(b.Dx(), b.Dy()) < upscaleBelow {
		return decodeOnce(upscale2(img))
	}
	return nil, nil
}

// decodeOnce 在一张图上把各种读取器都试一遍，按出现顺序去重。
func decodeOnce(img image.Image) ([]Code, error) {
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return nil, err
	}
	hints := map[gozxing.DecodeHintType]interface{}{gozxing.DecodeHintType_TRY_HARDER: true}

	var codes []Code
	add := func(r *gozxing.Result) {
		c := Code{Format: formatName(r.GetBarcodeFormat()), Text: r.GetText()}
		if c.Text != "" && !slices.Contains(codes, c) {
			codes = append(codes, c)
		}
	}
	// 读取器找不到码时返回 NotFound 之类的错误，属于正常情况，一律忽略。
	if rs, err := multiqr.NewQRCodeMultiReader().DecodeMultiple(bmp, hints); err == nil {
		for _, r := range rs {
			add(r)
		}
	}
	readers := []gozxing.Reader{
		datamatrix.NewDataMatrixReader(),
		aztec.NewAztecReader(),
		oned.NewMultiFormatUPCEANReader(hints),
		oned.NewCode128Reader(),
		oned.NewCode39Reader(),
		oned.NewCode93Reader(),
		oned.NewITFReader(),
		oned.NewCodaBarReader(),
	}
	for _, rd := range readers {
		if r, err := rd.Decode(bmp, hints); err == nil {
			add(r)
		}
	}
	return codes, nil
}

// formatName 返回码型的显示名称。
func formatName(f gozxing.BarcodeFormat) string {
	if name, ok := formatNames[f]; ok {
		return name
	}
	return f.String()
}

// upscale2 把图片按最近邻放大 2 倍，保持码的边缘锐利。
func upscale2(img image.Image) *image.Gray {
	b := img.Bounds()
	src := image.NewGray(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(src, src.Rect, img, b.Min, draw.Src)
	dst := image.NewGray(image.Rect(0, 0, b.Dx()*2, b.Dy()*2))
	for y := 0; y < dst.Rect.Dy(); y++ {
		srow := src.Pix[(y/2)*src.Stride:]
		drow := dst.Pix[y*dst.Stride:]
		for x := range dst.Rect.Dx() {
			drow[x] = srow[x/2]
		}
	}
	return dst
}

// EncodeQR 生成二维码（中级纠错，四周留 4 个模块的空白）：每个模块放大成整数个像素，使边长尽量接近又不超过 size。
// 内容按 UTF-8 编码，中文也能扫出来。
func EncodeQR(text string, size int) (*image.RGBA, error) {
	if text == "" {
		return nil, errors.New("没有要生成的内容")
	}
	hints := map[gozxing.EncodeHintType]interface{}{
		gozxing.EncodeHintType_ERROR_CORRECTION: "M",
		gozxing.EncodeHintType_MARGIN:           4,
	}
	m, err := qrcode.NewQRCodeWriter().Encode(text, gozxing.BarcodeFormat_QR_CODE, 0, 0, hints)
	if err != nil {
		return nil, err
	}
	n := m.GetWidth()
	cell := max(1, size/n)
	img := image.NewRGBA(image.Rect(0, 0, n*cell, n*cell))
	draw.Draw(img, img.Rect, image.NewUniform(color.White), image.Point{}, draw.Src)
	black := image.NewUniform(color.Black)
	for y := range n {
		for x := range n {
			if m.Get(x, y) {
				draw.Draw(img, image.Rect(x*cell, y*cell, (x+1)*cell, (y+1)*cell), black, image.Point{}, draw.Src)
			}
		}
	}
	return img, nil
}
