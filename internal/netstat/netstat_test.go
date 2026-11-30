package netstat

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sleepEnv 不为空时，本测试进程是 TestKill 起的子进程，只负责睡着等被结束。
const sleepEnv = "GOCLOCK_NETSTAT_SLEEP"

// find 在端口表里找本进程占用的指定协议与端口。
func find(t *testing.T, proto string, port int) (Listener, []Listener) {
	t.Helper()
	ls, err := Listeners()
	if err != nil {
		t.Fatalf("Listeners 失败：%v", err)
	}
	for _, l := range ls {
		if l.Proto == proto && int(l.Port) == port && l.PID == uint32(os.Getpid()) {
			return l, ls
		}
	}
	t.Fatalf("端口表里没有本进程的 %s %d（共 %d 条）", proto, port, len(ls))
	return Listener{}, nil
}

func TestListenersFindsOwnSockets(t *testing.T) {
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	udp, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()

	tcpPort := tcp.Addr().(*net.TCPAddr).Port
	l, ls := find(t, "TCP", tcpPort)
	if l.Addr.String() != "127.0.0.1" || !l.LoopbackOnly() {
		t.Errorf("TCP 地址应为 127.0.0.1，实际 %v", l.Addr)
	}
	exe, _ := os.Executable()
	if !strings.EqualFold(l.Path, exe) || !strings.EqualFold(l.Process, filepath.Base(exe)) {
		t.Errorf("进程信息不对：%q %q，期望 %q", l.Process, l.Path, exe)
	}
	if r := TCPReach(ls, uint16(tcpPort)); r != LoopbackOnly {
		t.Errorf("只监听 127.0.0.1 时应判定为 LoopbackOnly，实际 %d", r)
	}

	u, _ := find(t, "UDP", udp.LocalAddr().(*net.UDPAddr).Port)
	if u.Addr.String() != "::1" {
		t.Errorf("UDP 地址应为 ::1，实际 %v", u.Addr)
	}
}

func TestTCPReachAllAddresses(t *testing.T) {
	tcp, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	port := tcp.Addr().(*net.TCPAddr).Port
	_, ls := find(t, "TCP", port)
	if r := TCPReach(ls, uint16(port)); r != LAN {
		t.Errorf("监听全部地址时应判定为 LAN，实际 %d", r)
	}
	if r := TCPReach(ls, 1); r != NotListening {
		t.Errorf("没人监听的端口应判定为 NotListening，实际 %d", r)
	}
}

func TestKill(t *testing.T) {
	if os.Getenv(sleepEnv) != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestKill$")
	cmd.Env = append(os.Environ(), sleepEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := Kill(uint32(cmd.Process.Pid)); err != nil {
		t.Fatalf("结束子进程失败：%v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("Kill 之后子进程没有退出")
	}
	if err := Kill(4); err == nil {
		t.Error("结束 System 进程应当报错")
	}
}
