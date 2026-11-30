// Package decode 识别并解析开发中常见的几类文本：JWT、时间戳与日期时间、JSON、Base64。
//
// 纯逻辑，不碰界面也不联网。「本地时区」一律取调用方传入的 now 所在的时区，方便测试。
package decode

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // 注册解码器，Base64 解出图片时读尺寸
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Kind 是内容类型。
type Kind int

const (
	// KindAuto 表示自动判断类型（只用于指定类型时）。
	KindAuto Kind = iota
	KindJWT
	KindTime
	KindJSON
	KindBase64
)

// Kinds 是下拉框里可选的类型，顺序与 Kind 的取值一致。
var Kinds = []Kind{KindAuto, KindJWT, KindTime, KindJSON, KindBase64}

// String 返回类型的中文名。
func (k Kind) String() string {
	switch k {
	case KindJWT:
		return "JWT"
	case KindTime:
		return "时间"
	case KindJSON:
		return "JSON"
	case KindBase64:
		return "Base64"
	}
	return "自动"
}

// Result 是解析结果：Kind 是实际按哪种类型解析的，Text 是给人看的结果全文。
type Result struct {
	Kind Kind
	Text string
}

// Parse 按 kind 解析 input；kind 为 KindAuto 时依次尝试 JWT、JSON、时间、Base64。
// 解析不了时返回的错误就是给用户看的说明。
func Parse(kind Kind, input string, now time.Time) (Result, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return Result{}, errors.New("没有内容。把要解析的文字粘贴到上面。")
	}
	parsers := []struct {
		kind Kind
		// sure 用于自动判断：只有看起来确实是这种类型时才采用，避免把普通单词当成 Base64。
		sure  func(string) bool
		parse func(string, time.Time) (string, error)
	}{
		{KindJWT, looksLikeJWT, parseJWT},
		{KindJSON, looksLikeJSON, func(s string, _ time.Time) (string, error) { return parseJSON(s) }},
		{KindTime, looksLikeTime, parseTime},
		{KindBase64, looksLikeBase64, func(s string, _ time.Time) (string, error) { return parseBase64(s) }},
	}
	for _, p := range parsers {
		if kind == p.kind {
			text, err := p.parse(s, now)
			return Result{Kind: p.kind, Text: text}, err
		}
		if kind == KindAuto && p.sure(s) {
			if text, err := p.parse(s, now); err == nil {
				return Result{Kind: p.kind, Text: text}, nil
			}
		}
	}
	return Result{}, errors.New("认不出这段内容。试过 JWT、JSON、时间、Base64，可以在右上角指定类型再看具体哪里不对。")
}

// ---------- JWT ----------

// jwtPattern 是 JWT 的外形：三段 base64url，签名段可以为空（未签名的令牌）。
var jwtPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*$`)

// stripBearer 去掉从请求头里复制来时带的「Bearer 」前缀。
func stripBearer(s string) string {
	if len(s) > 7 && strings.EqualFold(s[:7], "bearer ") {
		return strings.TrimSpace(s[7:])
	}
	return s
}

// looksLikeJWT 判断是否是 JWT：外形对，且头部能解出带 alg 的 JSON。
func looksLikeJWT(s string) bool {
	s = stripBearer(s)
	if !jwtPattern.MatchString(s) {
		return false
	}
	head, err := decodeSegment(strings.SplitN(s, ".", 2)[0])
	return err == nil && bytes.Contains(head, []byte(`"alg"`))
}

// decodeSegment 解码一段 base64url，带不带补齐的等号都认。
func decodeSegment(seg string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(seg, "="))
}

// jwtTimeClaims 是要换算成时间的声明及其中文名。
var jwtTimeClaims = []struct{ key, name string }{
	{"exp", "过期时间"},
	{"iat", "签发时间"},
	{"nbf", "生效时间"},
}

// parseJWT 格式化 JWT 的头部与载荷，并把 exp、iat、nbf 换算成本地时间。不校验签名。
func parseJWT(s string, now time.Time) (string, error) {
	parts := strings.Split(stripBearer(s), ".")
	if len(parts) != 3 {
		return "", errors.New("JWT 应由两个点分成三段")
	}
	var b strings.Builder
	var claims map[string]any
	for i, title := range []string{"头部", "载荷"} {
		raw, err := decodeSegment(parts[i])
		if err != nil {
			return "", fmt.Errorf("JWT 的%s不是有效的 base64url：%v", title, err)
		}
		pretty, err := indentJSON(raw)
		if err != nil {
			return "", fmt.Errorf("JWT 的%s不是 JSON：%v", title, err)
		}
		fmt.Fprintf(&b, "%s\n%s\n\n", title, pretty)
		if i == 1 {
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			_ = dec.Decode(&claims)
		}
	}
	var lines []string
	for _, c := range jwtTimeClaims {
		n, ok := claims[c.key].(json.Number)
		if !ok {
			continue
		}
		sec, err := n.Float64()
		if err != nil {
			continue
		}
		t := time.Unix(0, int64(sec*1e9)).In(now.Location())
		line := fmt.Sprintf("%s  %s  %s（UTC %s）  %s", c.key, c.name, t.Format(dateTimeLayout), t.UTC().Format("15:04:05"), relative(t, now))
		if c.key == "exp" {
			if t.After(now) {
				line += "，未过期"
			} else {
				line += "，已过期"
			}
		}
		lines = append(lines, line)
	}
	if len(lines) > 0 {
		b.WriteString("时间字段\n" + strings.Join(lines, "\n") + "\n\n")
	}
	if parts[2] == "" {
		b.WriteString("这个令牌没有签名。")
	} else {
		b.WriteString("签名没有校验：这里只解码内容，不能说明令牌是真的。")
	}
	return b.String(), nil
}

// ---------- JSON ----------

// looksLikeJSON 判断是否像 JSON：以 { [ 开头，或是一整段被引号包起来、转义过的 JSON。
func looksLikeJSON(s string) bool {
	switch s[0] {
	case '{', '[':
		return true
	case '"':
		return strings.Contains(s, `\"`) || strings.HasPrefix(s, `"{`) || strings.HasPrefix(s, `"[`)
	}
	return false
}

// parseJSON 格式化 JSON（保持原来的字段顺序）。日志里常见的「转义成字符串的 JSON」先去掉一层转义；
// 格式有错时指出第几行第几列。
func parseJSON(s string) (string, error) {
	note := ""
	if inner, ok := unescapeJSON(s); ok {
		s, note = inner, "（原文是转义过的字符串，已去掉一层转义）\n\n"
	}
	pretty, err := indentJSON([]byte(s))
	if err != nil {
		return "", err
	}
	return note + pretty, nil
}

// unescapeJSON 处理两种转义过的 JSON：带外层引号的 JSON 字符串，以及没有外层引号、内部引号写成 \" 的片段。
// 去掉转义后必须是 { 或 [ 开头的合法 JSON 才算。
func unescapeJSON(s string) (string, bool) {
	candidates := []string{s}
	if !strings.HasPrefix(s, `"`) && strings.Contains(s, `\"`) {
		candidates = append(candidates, `"`+s+`"`)
	}
	for _, c := range candidates {
		if !strings.HasPrefix(c, `"`) {
			continue
		}
		var inner string
		if json.Unmarshal([]byte(c), &inner) != nil {
			continue
		}
		inner = strings.TrimSpace(inner)
		if inner != "" && (inner[0] == '{' || inner[0] == '[') && json.Valid([]byte(inner)) {
			return inner, true
		}
	}
	return "", false
}

// indentJSON 用两个空格缩进 JSON；出错时换算出行列号，并把出错的那一行和位置标出来。
func indentJSON(raw []byte) (string, error) {
	var buf bytes.Buffer
	err := json.Indent(&buf, raw, "", "  ")
	if err == nil {
		return buf.String(), nil
	}
	var syn *json.SyntaxError
	if !errors.As(err, &syn) {
		return "", fmt.Errorf("JSON 格式有误（原文：%v）", err)
	}
	off := min(int(syn.Offset), len(raw))
	before := raw[:off]
	line := bytes.Count(before, []byte("\n")) + 1
	start := bytes.LastIndexByte(before, '\n') + 1
	col := utf8.RuneCount(raw[start:off])
	end := bytes.IndexByte(raw[start:], '\n')
	if end < 0 {
		end = len(raw) - start
	}
	text := strings.TrimRight(string(raw[start:start+end]), "\r")
	caret := strings.Repeat(" ", max(col-1, 0)) + "^"
	return "", fmt.Errorf("JSON 格式有误：第 %d 行第 %d 列附近（原文：%v）\n\n%s\n%s", line, col, err, text, caret)
}

// ---------- 时间 ----------

// dateTimeLayout 是结果里显示时间用的格式。
const dateTimeLayout = "2006-01-02 15:04:05"

// timestampPattern 是纯数字时间戳（可带小数，表示带小数的秒）。
var timestampPattern = regexp.MustCompile(`^\d{9,19}(\.\d+)?$`)

// zonedLayouts 是带时区的日期时间格式，zonelessLayouts 是不带时区的。
var (
	zonedLayouts = []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999 Z07:00",
		"2006-01-02T15:04:05.999999999 Z07:00",
		time.RFC1123,
		time.RFC1123Z,
	}
	zonelessLayouts = []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04",
		"2006/1/2 15:04:05.999999999",
		"2006/1/2 15:04",
		"2006-01-02",
		"2006/1/2",
	}
)

// looksLikeTime 判断是否像时间戳或日期时间文本。
func looksLikeTime(s string) bool {
	if timestampPattern.MatchString(s) {
		return true
	}
	_, _, ok := parseDateTime(s)
	return ok
}

// parseDateTime 解析日期时间文本，返回时间以及文本里是否带时区。不带时区的按 UTC 读出数值。
func parseDateTime(s string) (time.Time, bool, bool) {
	for _, l := range zonedLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, true, true
		}
	}
	for _, l := range zonelessLayouts {
		if t, err := time.ParseInLocation(l, s, time.UTC); err == nil {
			return t, false, true
		}
	}
	return time.Time{}, false, false
}

// parseTime 把时间戳换成本地时间、UTC 时间，或把日期时间文本换成时间戳。
func parseTime(s string, now time.Time) (string, error) {
	loc := now.Location()
	if timestampPattern.MatchString(s) {
		t, unit, err := parseTimestamp(s)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Unix 时间戳（%s）\n\n%s", unit, describeInstant(t, now)), nil
	}
	t, zoned, ok := parseDateTime(s)
	if !ok {
		return "", errors.New("认不出这个时间。支持 10/13/16/19 位时间戳，以及 2026-11-30 14:00:00、2026-11-30T06:00:00Z 这类写法。")
	}
	if zoned {
		return "带时区的时间\n\n" + describeInstant(t, now), nil
	}
	asLocal := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc)
	var b strings.Builder
	b.WriteString("没有写时区，按两种理解分别换算（库里存的是 UTC 时，一般是第一种）：\n\n")
	fmt.Fprintf(&b, "按 UTC 理解\n  本地时间  %s（%s）\n  时间戳    %d（秒）  %d（毫秒）\n\n",
		t.In(loc).Format(dateTimeLayout), zoneName(t.In(loc)), t.Unix(), t.UnixMilli())
	fmt.Fprintf(&b, "按本地时间（%s）理解\n  UTC 时间  %s\n  时间戳    %d（秒）  %d（毫秒）",
		zoneName(asLocal), asLocal.UTC().Format(dateTimeLayout), asLocal.Unix(), asLocal.UnixMilli())
	return b.String(), nil
}

// parseTimestamp 按位数判断时间戳的单位：10 位以内是秒，13 位毫秒，16 位微秒，19 位纳秒。
func parseTimestamp(s string) (time.Time, string, error) {
	if strings.Contains(s, ".") {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return time.Time{}, "", err
		}
		return time.Unix(0, int64(f*1e9)), "秒，带小数", nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("数字太大：%v", err)
	}
	switch d := len(s); {
	case d <= 11:
		return time.Unix(n, 0), "秒", nil
	case d <= 14:
		return time.UnixMilli(n), "毫秒", nil
	case d <= 17:
		return time.UnixMicro(n), "微秒", nil
	default:
		return time.Unix(0, n), "纳秒", nil
	}
}

// describeInstant 列出一个时刻的本地时间、UTC 时间、ISO 8601 写法、时间戳与离现在多久。
func describeInstant(t, now time.Time) string {
	local := t.In(now.Location())
	return fmt.Sprintf("本地时间  %s %s（%s）\nUTC 时间  %s\nISO 8601  %s\n时间戳    %d（秒）  %d（毫秒）\n距离现在  %s",
		local.Format(dateTimeLayout), weekday(local), zoneName(local),
		t.UTC().Format(dateTimeLayout),
		local.Format(time.RFC3339),
		t.Unix(), t.UnixMilli(),
		relative(t, now))
}

// weekday 返回中文星期。
func weekday(t time.Time) string {
	return [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}[t.Weekday()]
}

// zoneName 返回形如 UTC+08:00 的时区写法。
func zoneName(t time.Time) string {
	_, off := t.Zone()
	sign := '+'
	if off < 0 {
		sign, off = '-', -off
	}
	return fmt.Sprintf("UTC%c%02d:%02d", sign, off/3600, off%3600/60)
}

// relative 返回 t 相对 now 的说法，例如「3 小时 5 分钟后」「25 分钟前」「刚刚」。
func relative(t, now time.Time) string {
	d := t.Sub(now)
	suffix := "后"
	if d < 0 {
		d, suffix = -d, "前"
	}
	if d < time.Second {
		return "就是现在"
	}
	return humanDuration(d) + suffix
}

// humanDuration 把时长写成最多两级的中文，例如「2 天 3 小时」「25 分钟」「40 秒」。
func humanDuration(d time.Duration) string {
	units := []struct {
		size time.Duration
		name string
	}{
		{365 * 24 * time.Hour, "年"},
		{24 * time.Hour, "天"},
		{time.Hour, "小时"},
		{time.Minute, "分钟"},
		{time.Second, "秒"},
	}
	var parts []string
	for _, u := range units {
		if n := d / u.size; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, u.name))
			d -= n * u.size
		} else if len(parts) > 0 {
			break
		}
		if len(parts) == 2 {
			break
		}
	}
	return strings.Join(parts, " ")
}

// ---------- Base64 ----------

// base64Pattern 是 Base64 允许出现的字符（标准与 URL 安全两套都算）。
var base64Pattern = regexp.MustCompile(`^[A-Za-z0-9+/_-]+={0,2}$`)

// base64Encodings 是依次尝试的写法。
var base64Encodings = []struct {
	name string
	enc  *base64.Encoding
}{
	{"标准", base64.StdEncoding},
	{"标准，无补齐", base64.RawStdEncoding},
	{"URL 安全", base64.URLEncoding},
	{"URL 安全，无补齐", base64.RawURLEncoding},
}

// compactBase64 去掉换行与空白（MIME 等格式每 76 个字符换一行）。
func compactBase64(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// decodeBase64 依次用各种写法解码，返回结果与用上的写法。
func decodeBase64(s string) ([]byte, string, bool) {
	s = compactBase64(s)
	if !base64Pattern.MatchString(s) {
		return nil, "", false
	}
	for _, e := range base64Encodings {
		if b, err := e.enc.DecodeString(s); err == nil {
			return b, e.name, true
		}
	}
	return nil, "", false
}

// looksLikeBase64 判断是否值得当成 Base64：至少 8 个字符、不是纯数字，解出来是像样的文本或认得出的文件。
// 普通英文单词碰巧也是合法的 Base64，解出来却是乱码，这种不算。
func looksLikeBase64(s string) bool {
	c := compactBase64(s)
	if len(c) < 8 || strings.Trim(c, "0123456789") == "" {
		return false
	}
	b, _, ok := decodeBase64(c)
	if !ok || len(b) == 0 {
		return false
	}
	return fileType(b) != "" || printableText(b)
}

// printableText 判断字节是不是正常的 UTF-8 文本（控制字符除了换行、制表都不该出现）。
func printableText(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, r := range string(b) {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

// fileSignatures 是按文件头识别的常见类型。
var fileSignatures = []struct {
	magic string
	name  string
}{
	{"\x89PNG\r\n\x1a\n", "PNG 图片"},
	{"\xff\xd8\xff", "JPEG 图片"},
	{"GIF87a", "GIF 图片"},
	{"GIF89a", "GIF 图片"},
	{"%PDF-", "PDF 文档"},
	{"\x1f\x8b", "GZIP 压缩数据"},
	{"PK\x03\x04", "ZIP 压缩包（也可能是 docx、xlsx 等 Office 文件）"},
	{"BM", "BMP 图片"},
}

// fileType 按文件头判断类型，认不出返回空串。
func fileType(b []byte) string {
	for _, s := range fileSignatures {
		if bytes.HasPrefix(b, []byte(s.magic)) {
			return s.name
		}
	}
	return ""
}

// parseBase64 解码 Base64：是文本就显示文本（是 JSON 再格式化），是二进制就显示大小、类型与开头的十六进制。
func parseBase64(s string) (string, error) {
	b, name, ok := decodeBase64(s)
	if !ok {
		return "", errors.New("不是有效的 Base64：只能包含字母、数字、+ / - _，末尾最多两个 =，长度也要对得上")
	}
	head := fmt.Sprintf("Base64（%s），解码后 %d 字节", name, len(b))
	if printableText(b) {
		text := string(b)
		if t := strings.TrimSpace(text); t != "" && (t[0] == '{' || t[0] == '[') {
			if pretty, err := indentJSON([]byte(t)); err == nil {
				return head + "，内容是 JSON：\n\n" + pretty, nil
			}
		}
		return head + "，内容是文本：\n\n" + text, nil
	}
	kind := fileType(b)
	if kind == "" {
		kind = "二进制数据"
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(b)); err == nil {
		kind += fmt.Sprintf("（%d×%d）", cfg.Width, cfg.Height)
	}
	return fmt.Sprintf("%s，内容是%s。开头 %d 字节：\n\n%s", head, kind, min(len(b), hexDumpLimit), hexDump(b[:min(len(b), hexDumpLimit)])), nil
}

// hexDumpLimit 是二进制内容最多显示的字节数。
const hexDumpLimit = 256

// hexDump 按每行 16 字节输出偏移、十六进制与可见字符。
func hexDump(b []byte) string {
	var sb strings.Builder
	for off := 0; off < len(b); off += 16 {
		row := b[off:min(off+16, len(b))]
		fmt.Fprintf(&sb, "%08X  ", off)
		for i := range 16 {
			if i < len(row) {
				fmt.Fprintf(&sb, "%02X ", row[i])
			} else {
				sb.WriteString("   ")
			}
		}
		sb.WriteString(" |")
		for _, c := range row {
			if c >= 0x20 && c < 0x7f {
				sb.WriteByte(c)
			} else {
				sb.WriteByte('.')
			}
		}
		sb.WriteString("|\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}
