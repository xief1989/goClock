package record

import (
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"os"
	"path/filepath"
	"testing"
	"time"

	"goclock/internal/capture"
)

// frameBGRA 把 RGBA 图转成编码器要的 BGRA 字节。
func frameBGRA(img *image.RGBA) []byte {
	out := make([]byte, len(img.Pix))
	for i := 0; i < len(img.Pix); i += 4 {
		out[i], out[i+1], out[i+2], out[i+3] = img.Pix[i+2], img.Pix[i+1], img.Pix[i], 0xFF
	}
	return out
}

// solid 返回纯色底、在 sq 处画一个色块的图。
func solid(w, h int, bg color.RGBA, sq image.Rectangle, fg color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Rect, image.NewUniform(bg), image.Point{}, draw.Src)
	draw.Draw(img, sq, image.NewUniform(fg), image.Point{}, draw.Src)
	return img
}

// gradient 返回一张颜色远超 255 种的渐变图，用来走中位切分。
func gradient(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), uint8((x + y) * 127 / (w + h)), 0xFF})
		}
	}
	return img
}

// composite 按 GIF 的规则（处置方式 1、透明色不覆盖）把各帧叠成每一时刻的完整画面。
func composite(g *gif.GIF) []*image.RGBA {
	canvas := image.NewRGBA(image.Rect(0, 0, g.Config.Width, g.Config.Height))
	var out []*image.RGBA
	for _, fr := range g.Image {
		draw.Draw(canvas, fr.Rect, fr, fr.Rect.Min, draw.Over)
		snap := image.NewRGBA(canvas.Rect)
		copy(snap.Pix, canvas.Pix)
		out = append(out, snap)
	}
	return out
}

// maxDiff 返回两张图逐像素、逐分量的最大差值。
func maxDiff(a, b *image.RGBA) int {
	d := 0
	for i := range a.Pix {
		if i%4 == 3 {
			continue
		}
		d = max(d, absInt(int(a.Pix[i])-int(b.Pix[i])))
	}
	return d
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestGIFEncoderFrames(t *testing.T) {
	const w, h = 64, 48
	white := color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}
	red := color.RGBA{0xF5, 0x22, 0x2D, 0xFF}
	f0 := solid(w, h, white, image.Rect(4, 4, 20, 20), red)
	f2 := solid(w, h, white, image.Rect(30, 10, 46, 26), red)
	f3 := gradient(w, h)

	path := filepath.Join(t.TempDir(), "a.gif")
	enc, err := newGIFEncoder(path, w, h)
	if err != nil {
		t.Fatal(err)
	}
	const step = 1_000_000 // 100 毫秒
	for i, img := range []*image.RGBA{f0, f0, f2, f3} {
		if err := enc.writeFrame(frameBGRA(img), int64(i)*step, step); err != nil {
			t.Fatalf("写第 %d 帧失败：%v", i, err)
		}
	}
	if err := enc.finish(); err != nil {
		t.Fatal(err)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	g, err := gif.DecodeAll(f)
	if err != nil {
		t.Fatalf("标准库解不开生成的 GIF：%v", err)
	}
	if len(g.Image) != 3 {
		t.Fatalf("相同的第二帧应被合并，应有 3 帧，实际 %d", len(g.Image))
	}
	// 第一帧停留了两个帧距（第二帧没变），之后各一个帧距。
	if want := []int{20, 10, 10}; g.Delay[0] != want[0] || g.Delay[1] != want[1] || g.Delay[2] != want[2] {
		t.Errorf("停留时间应为 %v（单位 10 毫秒），实际 %v", want, g.Delay)
	}
	if g.LoopCount != 0 {
		t.Errorf("应无限循环播放，实际 LoopCount=%d", g.LoopCount)
	}
	if r := g.Image[1].Rect; r != image.Rect(4, 4, 46, 26) {
		t.Errorf("第二帧只应包含变化的区域，实际 %v", r)
	}

	frames := composite(g)
	if d := maxDiff(frames[0], f0); d != 0 {
		t.Errorf("颜色少于 255 种时应无损，第一帧最大误差 %d", d)
	}
	if d := maxDiff(frames[1], f2); d != 0 {
		t.Errorf("增量帧叠加后应与原图一致，最大误差 %d", d)
	}
	// 渐变图有 3072 种颜色，压进 255 色是最坏情况，每个分量差十几级肉眼看不出。
	if d := maxDiff(frames[2], f3); d > 16 {
		t.Errorf("渐变图减色后误差应很小，实际最大误差 %d", d)
	}
}

func TestGIFEncoderNoFrames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.gif")
	enc, err := newGIFEncoder(path, 32, 32)
	if err != nil {
		t.Fatal(err)
	}
	if err := enc.finish(); err == nil {
		t.Error("一帧都没录到时应报错")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("一帧都没录到时应删掉文件：%v", err)
	}
}

func TestRecordScreenRegionGIF(t *testing.T) {
	if os.Getenv("GOCLOCK_RECORD_TEST") == "" {
		t.Skip("未设置 GOCLOCK_RECORD_TEST，跳过真实录屏")
	}
	vs := capture.VirtualScreen()
	path := filepath.Join(t.TempDir(), "screen.gif")
	rec, err := Start(Options{Rect: image.Rect(vs.Min.X, vs.Min.Y, vs.Min.X+400, vs.Min.Y+300), FPS: 30, Cursor: true, Path: path, GIF: true})
	if err != nil {
		t.Fatalf("开始录制失败：%v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if err := rec.Stop(); err != nil {
		t.Fatalf("结束录制失败：%v", err)
	}
	if frames := rec.Frames(); frames < 10 || frames > 18 {
		t.Errorf("GIF 固定每秒 %d 帧，1.5 秒应抓 15 帧左右：%d", GIFFPS, frames)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	g, err := gif.DecodeAll(f)
	if err != nil {
		t.Fatalf("解不开录下的 GIF：%v", err)
	}
	total := 0
	for _, d := range g.Delay {
		total += d
	}
	if total < 120 || total > 180 {
		t.Errorf("各帧停留时间之和应约 150（1.5 秒），实际 %d", total)
	}
	info, _ := f.Stat()
	t.Logf("%d 帧写出 %d 帧，共 %d 字节", rec.Frames(), len(g.Image), info.Size())
}
