package record

import (
	"bufio"
	"compress/lzw"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"slices"
)

// GIF 编码：边录边写进文件，不把整段画面攒在内存里。
//
// 每帧只写与上一帧相比变了的那块矩形，块里没变的像素标成透明，画面静止时几乎不占体积；
// 连续相同的帧不写，延长上一帧的停留时间。每帧单独配调色板：颜色不超过 255 种时原样保留（界面截图多半如此，文字不失真），
// 超过时用中位切分挑 255 种。

// GIFFPS 是录 GIF 的帧率：GIF 的延时以 10 毫秒为单位，帧率再高体积涨得快、看起来也没多大差别。
const GIFFPS = 10

// gifMaxColors 是每帧调色板最多的颜色数，留一个位置给透明色。
const gifMaxColors = 255

// gifMinDelay 是一帧最短的停留时间（单位 10 毫秒）：浏览器会把小于 2 的延时当成 10，反而变慢。
const gifMinDelay = 2

// gifFrame 是一帧已经编好、等着写出的画面。要等下一帧到来才知道它该停留多久，所以先存着。
type gifFrame struct {
	rect        image.Rectangle
	palette     []byte // RGB 依次排列
	transparent int    // 透明色的下标，-1 表示不用透明
	pix         []byte // rect 内每个像素的调色板下标
	start       int64  // 开始显示的时间，单位 100 纳秒
}

// gifEncoder 把一帧帧 BGRA 画面写成 GIF 动图。
type gifEncoder struct {
	f      *os.File
	w      *bufio.Writer
	width  int
	height int
	// prev 是上一帧的完整画面，用来找变化区域。
	prev    []byte
	pending *gifFrame
	// lastEnd 是最后一帧应当结束显示的时间。
	lastEnd int64
	err     error
}

// newGIFEncoder 创建文件并写好文件头与循环播放标记。
func newGIFEncoder(path string, width, height int) (*gifEncoder, error) {
	if width > 0xFFFF || height > 0xFFFF {
		return nil, errors.New("区域太大，GIF 的宽高不能超过 65535")
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	e := &gifEncoder{f: f, w: bufio.NewWriterSize(f, 64*1024), width: width, height: height}
	e.write([]byte("GIF89a"))
	e.u16(width)
	e.u16(height)
	// 不用全局调色板，每帧自带；背景色下标 0，像素宽高比不指定。
	e.write([]byte{0, 0, 0})
	// NETSCAPE2.0 扩展：无限循环播放。
	e.write([]byte{0x21, 0xFF, 0x0B})
	e.write([]byte("NETSCAPE2.0"))
	e.write([]byte{3, 1, 0, 0, 0})
	if e.err != nil {
		f.Close()
		return nil, e.err
	}
	return e, nil
}

// write 写入字节，出错后不再写，错误留到 finish 时返回。
func (e *gifEncoder) write(b []byte) {
	if e.err == nil {
		_, e.err = e.w.Write(b)
	}
}

// u16 按小端写入一个 16 位整数。
func (e *gifEncoder) u16(v int) {
	e.write(binary.LittleEndian.AppendUint16(nil, uint16(v)))
}

// writeFrame 写入一帧。bgra 是自上而下、每行 width*4 字节的像素；时间单位是 100 纳秒。
func (e *gifEncoder) writeFrame(bgra []byte, timestamp, duration int64) error {
	if e.err != nil {
		return e.err
	}
	if len(bgra) != e.width*e.height*4 {
		return fmt.Errorf("帧大小不对：%d != %d", len(bgra), e.width*e.height*4)
	}
	e.lastEnd = timestamp + duration
	rect := image.Rect(0, 0, e.width, e.height)
	if e.prev != nil {
		rect = changedRect(e.prev, bgra, e.width, e.height)
		if rect.Empty() {
			// 画面没变：不写新帧，上一帧自然停留得更久。
			return nil
		}
	}
	frame := e.encodeFrame(bgra, rect, timestamp)
	e.flushPending(timestamp)
	e.pending = frame
	if e.prev == nil {
		e.prev = make([]byte, len(bgra))
	}
	copy(e.prev, bgra)
	return e.err
}

// finish 写出最后一帧与文件尾，关闭文件。一帧都没录到（例如屏幕一直锁着）时删掉文件并报错，免得留下打不开的 GIF。
func (e *gifEncoder) finish() error {
	if e.prev == nil {
		e.f.Close()
		os.Remove(e.f.Name())
		return errors.New("没有录到任何画面（屏幕可能处于锁定状态）")
	}
	e.flushPending(e.lastEnd)
	e.write([]byte{0x3B})
	if e.err == nil {
		e.err = e.w.Flush()
	}
	if err := e.f.Close(); e.err == nil {
		e.err = err
	}
	return e.err
}

// flushPending 把等着的那一帧写出去，停留到 end 为止。
func (e *gifEncoder) flushPending(end int64) {
	p := e.pending
	if p == nil {
		return
	}
	e.pending = nil
	delay := min(max(int((end-p.start+50_000)/100_000), gifMinDelay), 0xFFFF)

	// 图形控制扩展：保留上一帧（处置方式 1），按需开启透明色。
	packed := byte(1 << 2)
	trans := 0
	if p.transparent >= 0 {
		packed |= 1
		trans = p.transparent
	}
	e.write([]byte{0x21, 0xF9, 4, packed})
	e.u16(delay)
	e.write([]byte{byte(trans), 0})

	// 图像描述符与局部调色板：调色板长度必须是 2 的幂，不足的补黑色。
	bits := 1
	for 1<<bits < len(p.palette)/3 {
		bits++
	}
	e.write([]byte{0x2C})
	e.u16(p.rect.Min.X)
	e.u16(p.rect.Min.Y)
	e.u16(p.rect.Dx())
	e.u16(p.rect.Dy())
	e.write([]byte{0x80 | byte(bits-1)})
	pal := make([]byte, 3<<bits)
	copy(pal, p.palette)
	e.write(pal)

	litWidth := max(2, bits)
	e.write([]byte{byte(litWidth)})
	bw := &blockWriter{w: e}
	lw := lzw.NewWriter(bw, lzw.LSB, litWidth)
	if _, err := lw.Write(p.pix); err != nil && e.err == nil {
		e.err = err
	}
	if err := lw.Close(); err != nil && e.err == nil {
		e.err = err
	}
	bw.flush()
	e.write([]byte{0})
}

// blockWriter 把 LZW 数据切成 GIF 要求的、每块最多 255 字节的数据子块。
type blockWriter struct {
	w   *gifEncoder
	buf []byte
}

// Write 攒满 255 字节就写出一块。
func (b *blockWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		k := min(255-len(b.buf), len(p))
		b.buf = append(b.buf, p[:k]...)
		p = p[k:]
		if len(b.buf) == 255 {
			b.flush()
		}
	}
	return n, b.w.err
}

// flush 写出攒着的不满一块的数据。
func (b *blockWriter) flush() {
	if len(b.buf) == 0 {
		return
	}
	b.w.write([]byte{byte(len(b.buf))})
	b.w.write(b.buf)
	b.buf = b.buf[:0]
}

var _ io.Writer = (*blockWriter)(nil)

// changedRect 返回两帧之间有变化的像素围成的最小矩形，没变化时返回空矩形。只比较 BGR，忽略 A。
func changedRect(prev, cur []byte, width, height int) image.Rectangle {
	r := image.Rectangle{}
	found := false
	for y := range height {
		row := y * width * 4
		minX, maxX := -1, -1
		for x := range width {
			i := row + x*4
			if prev[i] != cur[i] || prev[i+1] != cur[i+1] || prev[i+2] != cur[i+2] {
				if minX < 0 {
					minX = x
				}
				maxX = x
			}
		}
		if minX < 0 {
			continue
		}
		line := image.Rect(minX, y, maxX+1, y+1)
		if found {
			r = r.Union(line)
		} else {
			r, found = line, true
		}
	}
	return r
}

// encodeFrame 为 rect 内的画面配调色板并换算成下标。不是第一帧时，块里没变的像素标成透明。
func (e *gifEncoder) encodeFrame(bgra []byte, rect image.Rectangle, start int64) *gifFrame {
	unchanged := func(i int) bool {
		return e.prev != nil && e.prev[i] == bgra[i] && e.prev[i+1] == bgra[i+1] && e.prev[i+2] == bgra[i+2]
	}
	// 先统计块里变了的像素用到哪些颜色。
	counts := map[uint32]int{}
	hasTransparent := false
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			i := (y*e.width + x) * 4
			if unchanged(i) {
				hasTransparent = true
				continue
			}
			counts[rgbKey(bgra[i+2], bgra[i+1], bgra[i])]++
		}
	}
	palette, index := buildPalette(counts)
	f := &gifFrame{rect: rect, palette: palette, transparent: -1, start: start}
	if hasTransparent {
		f.transparent = len(palette) / 3
		f.palette = append(f.palette, 0, 0, 0)
	}
	f.pix = make([]byte, 0, rect.Dx()*rect.Dy())
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			i := (y*e.width + x) * 4
			if unchanged(i) {
				f.pix = append(f.pix, byte(f.transparent))
				continue
			}
			f.pix = append(f.pix, index(rgbKey(bgra[i+2], bgra[i+1], bgra[i])))
		}
	}
	return f
}

// rgbKey 把颜色打包成一个整数。
func rgbKey(r, g, b byte) uint32 {
	return uint32(r)<<16 | uint32(g)<<8 | uint32(b)
}

// buildPalette 根据颜色统计生成调色板（RGB 依次排列）与「颜色 → 下标」的查找函数。
// 颜色不超过 gifMaxColors 种时原样使用；超过时先把颜色归到 15 位的格子里，再用中位切分挑出 gifMaxColors 种。
func buildPalette(counts map[uint32]int) ([]byte, func(uint32) byte) {
	if len(counts) <= gifMaxColors {
		keys := make([]uint32, 0, len(counts))
		for k := range counts {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		palette := make([]byte, 0, len(keys)*3)
		lookup := make(map[uint32]byte, len(keys))
		for i, k := range keys {
			palette = append(palette, byte(k>>16), byte(k>>8), byte(k))
			lookup[k] = byte(i)
		}
		return palette, func(k uint32) byte { return lookup[k] }
	}

	// 按 15 位格子汇总：每格记下颜色分量之和与像素数。
	type bucket struct {
		key              uint16
		n                int
		cr, cg, cb       int // 格子在三个分量上的位置，用于切分
		sumR, sumG, sumB int
	}
	cells := map[uint16]*bucket{}
	for k, n := range counts {
		r, g, b := int(k>>16&0xFF), int(k>>8&0xFF), int(k&0xFF)
		key := uint16(r>>3)<<10 | uint16(g>>3)<<5 | uint16(b>>3)
		c := cells[key]
		if c == nil {
			c = &bucket{key: key, cr: r >> 3, cg: g >> 3, cb: b >> 3}
			cells[key] = c
		}
		c.sumR += r * n
		c.sumG += g * n
		c.sumB += b * n
		c.n += n
	}
	all := make([]*bucket, 0, len(cells))
	for _, c := range cells {
		all = append(all, c)
	}
	slices.SortFunc(all, func(a, b *bucket) int { return int(a.key) - int(b.key) })

	// 中位切分：反复把「像素数 × 最长边」最大的盒子沿最长边按像素数对半切开。
	type box struct{ items []*bucket }
	extent := func(bx box) (axis, span, total int) {
		lo, hi := [3]int{31, 31, 31}, [3]int{}
		for _, c := range bx.items {
			v := [3]int{c.cr, c.cg, c.cb}
			for i := range 3 {
				lo[i], hi[i] = min(lo[i], v[i]), max(hi[i], v[i])
			}
			total += c.n
		}
		for i := range 3 {
			if hi[i]-lo[i] > span {
				axis, span = i, hi[i]-lo[i]
			}
		}
		return axis, span, total
	}
	boxes := []box{{items: all}}
	for len(boxes) < gifMaxColors {
		best, bestScore, bestAxis := -1, 0, 0
		for i, bx := range boxes {
			if len(bx.items) < 2 {
				continue
			}
			axis, span, total := extent(bx)
			if score := span * total; span > 0 && score > bestScore {
				best, bestScore, bestAxis = i, score, axis
			}
		}
		if best < 0 {
			break
		}
		items := boxes[best].items
		slices.SortFunc(items, func(a, b *bucket) int {
			va, vb := [3]int{a.cr, a.cg, a.cb}[bestAxis], [3]int{b.cr, b.cg, b.cb}[bestAxis]
			return va - vb
		})
		half, acc, cut := 0, 0, 1
		for _, c := range items {
			half += c.n
		}
		half /= 2
		for i, c := range items {
			acc += c.n
			if acc >= half {
				cut = min(max(i+1, 1), len(items)-1)
				break
			}
		}
		boxes[best] = box{items: items[:cut]}
		boxes = append(boxes, box{items: items[cut:]})
	}

	palette := make([]byte, 0, len(boxes)*3)
	for _, bx := range boxes {
		var sr, sg, sb, n int
		for _, c := range bx.items {
			sr, sg, sb, n = sr+c.sumR, sg+c.sumG, sb+c.sumB, n+c.n
		}
		palette = append(palette, byte(sr/n), byte(sg/n), byte(sb/n))
	}
	// 每个格子按平均色找最接近的调色板颜色，比直接用所属盒子的平均色误差小。
	cellIndex := make(map[uint16]byte, len(all))
	for _, c := range all {
		r, g, b := c.sumR/c.n, c.sumG/c.n, c.sumB/c.n
		best, bestDist := 0, -1
		for i := 0; i < len(palette); i += 3 {
			dr, dg, db := r-int(palette[i]), g-int(palette[i+1]), b-int(palette[i+2])
			if d := dr*dr + dg*dg + db*db; bestDist < 0 || d < bestDist {
				best, bestDist = i/3, d
			}
		}
		cellIndex[c.key] = byte(best)
	}
	return palette, func(k uint32) byte {
		r, g, b := k>>16&0xFF, k>>8&0xFF, k&0xFF
		return cellIndex[uint16(r>>3)<<10|uint16(g>>3)<<5|uint16(b>>3)]
	}
}
