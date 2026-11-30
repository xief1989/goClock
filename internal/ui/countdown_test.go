package ui

import (
	"testing"
	"time"
)

func TestCountdownListOrderAndDue(t *testing.T) {
	var l countdownList
	now := time.Date(2026, 11, 30, 14, 15, 0, 0, time.Local)
	long := l.add(now, 30, "开会", true)
	short := l.add(now, 10, "", false)

	if c, ok := l.next(); !ok || c != short {
		t.Fatalf("最早到点的应是 10 分钟那个，实际 %+v", c)
	}
	if !isCountdownID(long.id) || long.id == short.id {
		t.Errorf("标识应带前缀且互不相同：%q %q", long.id, short.id)
	}
	if got := l.takeDue(now.Add(9 * time.Minute)); len(got) != 0 {
		t.Errorf("没到点不应取出，实际 %d 个", len(got))
	}
	if got := l.takeDue(now.Add(10 * time.Minute)); len(got) != 1 || got[0] != short {
		t.Errorf("恰好到点应取出 10 分钟那个，实际 %v", got)
	}
	if got := l.takeDue(now.Add(2 * time.Hour)); len(got) != 1 || got[0] != long {
		t.Errorf("过点很久（例如睡眠唤醒）也应取出，实际 %v", got)
	}
	if _, ok := l.next(); ok {
		t.Error("全部取出后应为空")
	}
}

func TestCountdownCancel(t *testing.T) {
	var l countdownList
	now := time.Now()
	a := l.add(now, 5, "", true)
	b := l.add(now, 15, "", true)
	l.cancel(a.id)
	if c, ok := l.next(); !ok || c != b || len(l.items) != 1 {
		t.Errorf("取消后应只剩 15 分钟那个，实际 %v", l.items)
	}
}

func TestCountdownTexts(t *testing.T) {
	var l countdownList
	now := time.Date(2026, 11, 30, 14, 15, 0, 0, time.Local)
	plain := l.add(now, 90, "  ", true)
	named := l.add(now, 10, "看 A&B 构建", false)

	cases := []struct{ got, want string }{
		{plain.title(), "倒计时 1 小时 30 分钟到了"},
		{plain.message(), "14:15 设置的 1 小时 30 分钟倒计时"},
		{plain.menuText(), "15:45 到点 · 1 小时 30 分钟倒计时"},
		{named.title(), "看 A&B 构建"},
		{named.menuText(), "14:25 到点 · 看 A&&B 构建"},
		{formatMinutes(60), "1 小时"},
		{formatMinutes(5), "5 分钟"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("得到 %q，期望 %q", c.got, c.want)
		}
	}
}

func TestFormatRemain(t *testing.T) {
	cases := map[time.Duration]string{
		-5 * time.Second:                          "00:00",
		400 * time.Millisecond:                    "00:01",
		59 * time.Second:                          "00:59",
		10*time.Minute + 1500*time.Millisecond:    "10:02",
		time.Hour + 2*time.Minute + 3*time.Second: "1:02:03",
	}
	for d, want := range cases {
		if got := formatRemain(d); got != want {
			t.Errorf("formatRemain(%v) = %q，期望 %q", d, got, want)
		}
	}
}
