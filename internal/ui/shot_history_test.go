package ui

import (
	"image"
	"image/color"
	"testing"
)

func TestShrinkImage(t *testing.T) {
	small := image.NewRGBA(image.Rect(0, 0, 800, 600))
	if got := shrinkImage(small, 1600); got != small {
		t.Error("本来就不大的图应原样返回")
	}

	// 4000×9 的长条：按 3 倍缩成 1333×3，每个输出像素是 3×3 方块的平均色。
	long := image.NewRGBA(image.Rect(0, 0, 4000, 9))
	for y := range 9 {
		for x := range 4000 {
			v := uint8(0)
			if (x+y)%3 == 0 {
				v = 255
			}
			long.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	out := shrinkImage(long, 1600)
	if out.Rect.Dx() != 1333 || out.Rect.Dy() != 3 {
		t.Fatalf("尺寸应为 1333×3，实际 %v", out.Rect)
	}
	// 每个 3×3 方块里恰好 3 个白点，平均 85。
	if c := out.RGBAAt(10, 1); c.R != 85 || c.A != 255 {
		t.Errorf("平均色应为 85，实际 %v", c)
	}
}
