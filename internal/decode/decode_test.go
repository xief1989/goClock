package decode

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

// cst 是测试用的本地时区（UTC+8），now 是测试里的「现在」。
var (
	cst = time.FixedZone("CST", 8*3600)
	now = time.Date(2026, 11, 30, 14, 0, 0, 0, cst)
)

// mustParse 自动解析并断言识别成 want 类型、结果里包含全部片段。
func mustParse(t *testing.T, input string, want Kind, parts ...string) Result {
	t.Helper()
	res, err := Parse(KindAuto, input, now)
	if err != nil {
		t.Fatalf("解析 %q 失败：%v", input, err)
	}
	if res.Kind != want {
		t.Fatalf("%q 应识别为 %v，实际 %v：\n%s", input, want, res.Kind, res.Text)
	}
	for _, p := range parts {
		if !strings.Contains(res.Text, p) {
			t.Errorf("结果里缺少 %q：\n%s", p, res.Text)
		}
	}
	return res
}

// jwt 拼一个 JWT：头部 {"alg":"HS256","typ":"JWT"}，载荷由调用方给。
func jwt(payload string) string {
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + enc.EncodeToString([]byte(payload)) + ".c2ln"
}

func TestJWT(t *testing.T) {
	// exp 是本地 14:25，iat 是 13:00。
	token := jwt(`{"sub":"fei.xie","exp":1796019900,"iat":1796014800}`)
	mustParse(t, "Bearer "+token, KindJWT,
		`"alg": "HS256"`, `"sub": "fei.xie"`,
		"exp  过期时间  2026-11-30 14:25:00（UTC 06:25:00）  25 分钟后，未过期",
		"iat  签发时间  2026-11-30 13:00:00", "1 小时前",
		"签名没有校验")

	expired := jwt(`{"exp":1796007600}`)
	mustParse(t, expired, KindJWT, "3 小时前，已过期")
}

func TestJSON(t *testing.T) {
	mustParse(t, `{"b":1,"a":[true,null]}`, KindJSON, "{\n  \"b\": 1,\n  \"a\": [\n    true,\n    null\n  ]\n}")
	// 日志里转义过的两种写法。
	mustParse(t, `"{\"id\":7}"`, KindJSON, "去掉一层转义", `"id": 7`)
	mustParse(t, `{\"id\":7}`, KindJSON, "去掉一层转义", `"id": 7`)

	_, err := Parse(KindJSON, "{\n  \"a\": 1,\n  \"b\" 2\n}", now)
	if err == nil || !strings.Contains(err.Error(), "第 3 行第 7 列") || !strings.Contains(err.Error(), "  \"b\" 2\n      ^") {
		t.Errorf("格式错误应指出行列并标出位置，实际：%v", err)
	}
}

func TestTimestamps(t *testing.T) {
	mustParse(t, "1796018400", KindTime, "（秒）", "本地时间  2026-11-30 14:00:00 星期一（UTC+08:00）", "UTC 时间  2026-11-30 06:00:00", "就是现在")
	mustParse(t, "1796018400000", KindTime, "（毫秒）", "2026-11-30 14:00:00")
	mustParse(t, "1796018400000000", KindTime, "（微秒）", "2026-11-30 14:00:00")
	mustParse(t, "1796018400000000000", KindTime, "（纳秒）", "2026-11-30 14:00:00")
	mustParse(t, "1796014800.5", KindTime, "带小数", "13:00:00", "59 分钟 59 秒前")
}

func TestDateTimeText(t *testing.T) {
	// 库里复制出来的 UTC 时间没有时区：按 UTC 理解是本地 11:00。
	mustParse(t, "2026-11-30 03:00:00", KindTime,
		"按 UTC 理解\n  本地时间  2026-11-30 11:00:00（UTC+08:00）\n  时间戳    1796007600（秒）",
		"按本地时间（UTC+08:00）理解\n  UTC 时间  2026-11-29 19:00:00")
	mustParse(t, "2026-11-30T06:00:00Z", KindTime, "带时区", "本地时间  2026-11-30 14:00:00", "1796018400（秒）")
	mustParse(t, "2026-11-30T14:00:00.123+08:00", KindTime, "UTC 时间  2026-11-30 06:00:00")
	mustParse(t, "2026/11/30 3:00", KindTime, "按 UTC 理解")
}

func TestBase64(t *testing.T) {
	mustParse(t, base64.StdEncoding.EncodeToString([]byte("你好，GoClock")), KindBase64, "（标准）", "内容是文本", "你好，GoClock")
	// 编码结果 eyJrIjoiYT8-YiJ9 里有 -，只有 URL 安全写法解得开。
	mustParse(t, base64.RawURLEncoding.EncodeToString([]byte(`{"k":"a?>b"}`)), KindBase64, "（URL 安全）", "内容是 JSON", `"k": "a?>b"`)

	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	mustParse(t, png, KindBase64, "PNG 图片（1×1）", "00000000  89 50 4E 47", "|.PNG")
}

func TestAutoAvoidsFalsePositives(t *testing.T) {
	// 普通单词碰巧是合法 Base64，解出来是乱码，不应当成 Base64。
	if res, err := Parse(KindAuto, "Password", now); err == nil {
		t.Errorf("普通单词不应被识别，实际识别成 %v：\n%s", res.Kind, res.Text)
	}
	// 位数不对的数字不是时间戳。
	if _, err := Parse(KindAuto, "12345", now); err == nil {
		t.Error("5 位数字不应被识别成时间戳")
	}
	if _, err := Parse(KindAuto, "   ", now); err == nil || !strings.Contains(err.Error(), "没有内容") {
		t.Errorf("空白内容应提示没有内容，实际：%v", err)
	}
}

func TestForcedKindReportsReason(t *testing.T) {
	if _, err := Parse(KindJWT, "abc.def", now); err == nil || !strings.Contains(err.Error(), "三段") {
		t.Errorf("指定 JWT 时应说明哪里不对，实际：%v", err)
	}
	if _, err := Parse(KindBase64, "不是base64", now); err == nil {
		t.Error("指定 Base64 时非法字符应报错")
	}
}

func TestHumanDuration(t *testing.T) {
	cases := map[time.Duration]string{
		40 * time.Second:                "40 秒",
		25 * time.Minute:                "25 分钟",
		3*time.Hour + 5*time.Minute + 9: "3 小时 5 分钟",
		3*time.Hour + 9*time.Second:     "3 小时",
		50*time.Hour + 30*time.Minute:   "2 天 2 小时",
		400 * 24 * time.Hour:            "1 年 35 天",
	}
	for d, want := range cases {
		if got := humanDuration(d); got != want {
			t.Errorf("%v 得到 %q，期望 %q", d, got, want)
		}
	}
}
