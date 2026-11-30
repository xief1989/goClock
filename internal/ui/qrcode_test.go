package ui

import "testing"

func TestLocalizeURL(t *testing.T) {
	own := []string{"10.9.232.129", "192.168.22.1"}
	cases := []struct {
		in, ip string
		out    string
		port   uint16
		local  bool
	}{
		{"http://localhost:5173/#/wap/index?lang=zh", "10.9.232.129", "http://10.9.232.129:5173/#/wap/index?lang=zh", 5173, true},
		{"localhost:5173/abc", "10.9.232.129", "http://10.9.232.129:5173/abc", 5173, true},
		{"https://127.0.0.1/api", "10.9.232.129", "https://10.9.232.129/api", 443, true},
		{"http://[::1]:8080", "10.9.232.129", "http://10.9.232.129:8080", 8080, true},
		{"http://0.0.0.0:5000?x=1", "10.9.232.129", "http://10.9.232.129:5000?x=1", 5000, true},
		// 网址里已经是本机的局域网地址：不换，但要检查端口。
		{"http://192.168.22.1:7000/", "10.9.232.129", "http://192.168.22.1:7000/", 7000, true},
		{"10.9.232.129:9000", "10.9.232.129", "http://10.9.232.129:9000", 9000, true},
		// 别人的网址、普通文字、其他协议原样返回。
		{"https://www.example.com/s?wd=1", "10.9.232.129", "https://www.example.com/s?wd=1", 0, false},
		{"万得兰 GoClock", "10.9.232.129", "万得兰 GoClock", 0, false},
		{"ftp://localhost/file", "10.9.232.129", "ftp://localhost/file", 0, false},
		{"localhostfoo", "10.9.232.129", "localhostfoo", 0, false},
		// 本机没有局域网地址时不换，但仍然算指向本机。
		{"http://localhost:5173/", "", "http://localhost:5173/", 5173, true},
	}
	for _, c := range cases {
		out, port, local := localizeURL(c.in, c.ip, own)
		if out != c.out || port != c.port || local != c.local {
			t.Errorf("localizeURL(%q) = %q, %d, %v；期望 %q, %d, %v", c.in, out, port, local, c.out, c.port, c.local)
		}
	}
}

func TestIsWebLink(t *testing.T) {
	for s, want := range map[string]bool{
		"https://example.com/a?b=1": true,
		"HTTP://EXAMPLE.COM":        true,
		"file:///C:/Windows":        false,
		"ms-settings:display":       false,
		"https://a.com/ b":          false,
		"WL-20261130-0001":          false,
	} {
		if got := isWebLink(s); got != want {
			t.Errorf("isWebLink(%q) = %v，期望 %v", s, got, want)
		}
	}
}
