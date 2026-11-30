// Package netstat 列出本机正在监听的 TCP 端口与已绑定的 UDP 端口及其所属进程，并能结束进程。
//
// 数据来自 iphlpapi.dll 的 GetExtendedTcpTable / GetExtendedUdpTable（x/sys 没有封装），
// 进程名取自进程快照，完整路径用 QueryFullProcessImageName，拿不到（系统进程、权限不够）时留空。
package netstat

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi                = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
	procGetExtendedUdpTable = iphlpapi.NewProc("GetExtendedUdpTable")
)

// GetExtendedTcpTable / GetExtendedUdpTable 的表类型。
const (
	tcpTableOwnerPIDListener = 3
	udpTableOwnerPID         = 1
)

// 每行的字节数：IPv4 的 TCP 行是 6 个 DWORD，UDP 行 3 个；IPv6 的行带 16 字节地址与作用域编号。
const (
	tcpRowSize  = 24
	tcp6RowSize = 56
	udpRowSize  = 12
	udp6RowSize = 28
)

// Listener 是一个被占用的本地端口。
type Listener struct {
	// Proto 是 "TCP" 或 "UDP"。
	Proto string
	Addr  netip.Addr
	Port  uint16
	PID   uint32
	// Process 是进程名，例如 node.exe；Path 是程序完整路径，拿不到时为空。
	Process string
	Path    string
}

// LoopbackOnly 表示只监听了本机回环地址，局域网里的其他设备连不上。
func (l Listener) LoopbackOnly() bool {
	return l.Addr.IsLoopback()
}

// Listeners 返回所有监听中的 TCP 端口与已绑定的 UDP 端口，按端口、协议、地址排序。
func Listeners() ([]Listener, error) {
	var out []Listener
	for _, q := range []struct {
		proto   string
		family  uint32
		rowSize int
		read    func([]byte) (netip.Addr, uint16, uint32)
	}{
		{"TCP", windows.AF_INET, tcpRowSize, tcpRow},
		{"TCP", windows.AF_INET6, tcp6RowSize, tcp6Row},
		{"UDP", windows.AF_INET, udpRowSize, udpRow},
		{"UDP", windows.AF_INET6, udp6RowSize, udp6Row},
	} {
		proc, class := procGetExtendedTcpTable, uintptr(tcpTableOwnerPIDListener)
		if q.proto == "UDP" {
			proc, class = procGetExtendedUdpTable, udpTableOwnerPID
		}
		buf, err := table(proc, q.family, class)
		if err != nil {
			return nil, fmt.Errorf("读取 %s 端口表失败：%w", q.proto, err)
		}
		for _, row := range rows(buf, q.rowSize) {
			addr, port, pid := q.read(row)
			out = append(out, Listener{Proto: q.proto, Addr: addr, Port: port, PID: pid})
		}
	}
	fillProcesses(out)
	slices.SortFunc(out, func(a, b Listener) int {
		if a.Port != b.Port {
			return int(a.Port) - int(b.Port)
		}
		if c := strings.Compare(a.Proto, b.Proto); c != 0 {
			return c
		}
		return a.Addr.Compare(b.Addr)
	})
	return out, nil
}

// table 调用 GetExtended*Table 取回整张表；表在两次调用之间变大时重试。
func table(proc *windows.LazyProc, family uint32, class uintptr) ([]byte, error) {
	size := uint32(16 * 1024)
	for range 5 {
		buf := make([]byte, size)
		r, _, _ := proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(family), class, 0)
		switch windows.Errno(r) {
		case 0:
			return buf[:size], nil
		case windows.ERROR_INSUFFICIENT_BUFFER:
			size += 4 * 1024
			continue
		default:
			return nil, windows.Errno(r)
		}
	}
	return nil, errors.New("端口表一直在变化，稍后再试")
}

// rows 把表切成一行行：开头 4 字节是行数，后面紧跟定长的行。
func rows(buf []byte, rowSize int) [][]byte {
	if len(buf) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(buf))
	out := make([][]byte, 0, n)
	for i := range n {
		off := 4 + i*rowSize
		if off+rowSize > len(buf) {
			break
		}
		out = append(out, buf[off:off+rowSize])
	}
	return out
}

// port 把表里按网络字节序存放在低 16 位的端口号转成数值。
func port(b []byte) uint16 {
	return binary.BigEndian.Uint16(b[:2])
}

// tcpRow 解析 MIB_TCPROW_OWNER_PID：state、localAddr、localPort、remoteAddr、remotePort、pid。
func tcpRow(b []byte) (netip.Addr, uint16, uint32) {
	return netip.AddrFrom4([4]byte(b[4:8])), port(b[8:12]), binary.LittleEndian.Uint32(b[20:24])
}

// tcp6Row 解析 MIB_TCP6ROW_OWNER_PID：localAddr[16]、scopeId、localPort、remoteAddr[16]、remoteScopeId、remotePort、state、pid。
func tcp6Row(b []byte) (netip.Addr, uint16, uint32) {
	return netip.AddrFrom16([16]byte(b[0:16])), port(b[20:24]), binary.LittleEndian.Uint32(b[52:56])
}

// udpRow 解析 MIB_UDPROW_OWNER_PID：localAddr、localPort、pid。
func udpRow(b []byte) (netip.Addr, uint16, uint32) {
	return netip.AddrFrom4([4]byte(b[0:4])), port(b[4:8]), binary.LittleEndian.Uint32(b[8:12])
}

// udp6Row 解析 MIB_UDP6ROW_OWNER_PID：localAddr[16]、scopeId、localPort、pid。
func udp6Row(b []byte) (netip.Addr, uint16, uint32) {
	return netip.AddrFrom16([16]byte(b[0:16])), port(b[20:24]), binary.LittleEndian.Uint32(b[24:28])
}

// fillProcesses 补上进程名与程序路径。
func fillProcesses(ls []Listener) {
	names := processNames()
	paths := map[uint32]string{}
	for i := range ls {
		pid := ls[i].PID
		ls[i].Process = names[pid]
		path, ok := paths[pid]
		if !ok {
			path = processPath(pid)
			paths[pid] = path
		}
		ls[i].Path = path
		if ls[i].Process == "" && path != "" {
			ls[i].Process = filepath.Base(path)
		}
	}
}

// processNames 从进程快照里取 PID 到进程名的对照，系统进程也有名字。
func processNames() map[uint32]string {
	names := map[uint32]string{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return names
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		names[pe.ProcessID] = windows.UTF16ToString(pe.ExeFile[:])
	}
	return names
}

// processPath 返回进程的程序完整路径，打不开进程时返回空串。
func processPath(pid uint32) string {
	if pid == 0 || pid == 4 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

// IsSystem 表示 PID 属于系统空闲进程或 System，不能结束。
func IsSystem(pid uint32) bool {
	return pid == 0 || pid == 4
}

// Kill 结束进程。没有权限时返回的错误会说明需要管理员身份。
func Kill(pid uint32) error {
	if IsSystem(pid) {
		return errors.New("这是系统进程，不能结束")
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return errors.New("权限不足：这个进程属于管理员或系统，需要以管理员身份运行 GoClock 才能结束")
		}
		return fmt.Errorf("打开进程失败：%w", err)
	}
	defer windows.CloseHandle(h)
	if err := windows.TerminateProcess(h, 1); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return errors.New("权限不足：这个进程属于管理员或系统，需要以管理员身份运行 GoClock 才能结束")
		}
		return fmt.Errorf("结束进程失败：%w", err)
	}
	return nil
}

// Reach 描述某个 TCP 端口能不能从局域网访问。
type Reach int

const (
	// NotListening 表示没有程序在监听这个端口。
	NotListening Reach = iota
	// LoopbackOnly 表示只监听了 127.0.0.1 / ::1，手机等其他设备连不上。
	LoopbackOnly
	// LAN 表示监听了全部地址或局域网地址，其他设备可以连（防火墙放行的前提下）。
	LAN
)

// TCPReach 根据端口表判断 TCP 端口能不能从局域网访问。
func TCPReach(ls []Listener, port uint16) Reach {
	r := NotListening
	for _, l := range ls {
		if l.Proto != "TCP" || l.Port != port {
			continue
		}
		if !l.LoopbackOnly() {
			return LAN
		}
		r = LoopbackOnly
	}
	return r
}
