//go:build windows

package localport

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// list_windows.go lists sockets with GetExtendedTcpTable, which names each
// listener's owning process, and reads the owner's working directory out of
// its process parameters: Windows has no other way to ask another process
// where it is.
//
// The structures are read as bytes at their documented 64-bit offsets rather
// than into the x/sys/windows structs. Those hold pointers, and a pointer
// field filled with an address from another process is one the Go garbage
// collector may try to follow.

var (
	iphlpapi            = windows.NewLazySystemDLL("iphlpapi.dll")
	getExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
)

const (
	afINET                 = 2
	afINET6                = 23
	tcpTableOwnerPIDListen = 3 // TCP_TABLE_OWNER_PID_LISTENER
	errInsufficientBuffer  = 122
)

// List reads the IPv4 and IPv6 listener tables.
func List() ([]Listener, error) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return nil, ErrUnsupported
	}
	var out []Listener
	for _, af := range []uint32{afINET, afINET6} {
		rows, err := tcpTable(af)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	owners := map[int]Listener{}
	for i := range out {
		pid := out[i].PID
		o, ok := owners[pid]
		if !ok {
			o.Name, o.Cwd, o.System, o.CwdErr = inspect(pid)
			owners[pid] = o
		}
		out[i].Name, out[i].Cwd, out[i].System, out[i].CwdErr = o.Name, o.Cwd, o.System, o.CwdErr
	}
	return out, nil
}

// tcpTable reads one address family's listener table.
func tcpTable(af uint32) ([]Listener, error) {
	var size uint32
	var buf []byte
	for attempt := 0; attempt < 5; attempt++ {
		var p uintptr
		if len(buf) > 0 {
			p = uintptr(unsafe.Pointer(&buf[0]))
		}
		r, _, _ := getExtendedTcpTable.Call(p, uintptr(unsafe.Pointer(&size)), 0, uintptr(af), tcpTableOwnerPIDListen, 0)
		switch r {
		case 0:
			return parseTCPTable(buf, af), nil
		case errInsufficientBuffer:
			// The table can grow between the size query and the read; ask
			// again with room to spare.
			buf = make([]byte, size+512)
			size = uint32(len(buf))
		default:
			return nil, fmt.Errorf("GetExtendedTcpTable: %w", windows.Errno(r))
		}
	}
	return nil, errors.New("GetExtendedTcpTable: the table kept growing")
}

// parseTCPTable reads MIB_TCPTABLE_OWNER_PID or MIB_TCP6TABLE_OWNER_PID.
func parseTCPTable(buf []byte, af uint32) []Listener {
	if len(buf) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(buf))
	rowSize, addrAt, portAt, pidAt := 24, 4, 8, 20 // MIB_TCPROW_OWNER_PID
	if af == afINET6 {
		rowSize, addrAt, portAt, pidAt = 56, 0, 20, 52 // MIB_TCP6ROW_OWNER_PID
	}
	var out []Listener
	for i := 0; i < n; i++ {
		row := buf[4+i*rowSize:]
		if len(row) < rowSize {
			break
		}
		var addr netip.Addr
		if af == afINET6 {
			addr = netip.AddrFrom16([16]byte(row[addrAt : addrAt+16])).Unmap()
		} else {
			addr = netip.AddrFrom4([4]byte(row[addrAt : addrAt+4]))
		}
		out = append(out, Listener{
			Addr: addr,
			// The port is the low 16 bits of a DWORD, in network order.
			Port: int(binary.BigEndian.Uint16(row[portAt:])),
			PID:  int(binary.LittleEndian.Uint32(row[pidAt:])),
		})
	}
	return out
}

// errSystem marks a process of the operating system itself.
var errSystem = errors.New("system process")

// inspect reads a process's program name and working directory. system is
// true for a process of Windows itself: one whose program is under the
// Windows directory, or one so protected that not even its name can be read.
// No service is ever one of those, so they are left out of the
// count of processes that could not be inspected -- on an ordinary machine
// that is a dozen services, and counting them made the note meaningless.
func inspect(pid int) (name, cwd string, system bool, err error) {
	if pid == 0 || pid == 4 { // System Idle, System
		return "", "", true, errSystem
	}
	// The name first, with the least access there is: Windows grants it for
	// a process running with more rights than this one, which is exactly the
	// case worth naming.
	limited, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", "", true, errSystem
	}
	var exe [windows.MAX_PATH * 2]uint16
	size := uint32(len(exe))
	if windows.QueryFullProcessImageName(limited, 0, &exe[0], &size) == nil {
		image := windows.UTF16ToString(exe[:size])
		name = strings.TrimSuffix(filepath.Base(image), ".exe")
		if winDir, werr := windows.GetWindowsDirectory(); werr == nil && under(filepath.Clean(image), winDir) {
			_ = windows.CloseHandle(limited)
			return name, "", true, errSystem
		}
	}
	_ = windows.CloseHandle(limited)

	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		// Another user's process, or one running with more rights: listed,
		// and counted as one that could not be inspected.
		return name, "", false, err
	}
	defer windows.CloseHandle(h)

	var wow64 bool
	if err := windows.IsWow64Process(h, &wow64); err == nil && wow64 {
		// A 32-bit process keeps its parameters in 32-bit layout, at a
		// different address; the offsets below are for 64-bit ones.
		return name, "", false, errors.New("32-bit process")
	}
	cwd, err = processCwd(h)
	return name, cwd, false, err
}

// processCwd follows PROCESS_BASIC_INFORMATION → PEB → ProcessParameters →
// CurrentDirectory.DosPath in the other process's memory.
func processCwd(h windows.Handle) (string, error) {
	var pbi [48]byte // PROCESS_BASIC_INFORMATION, 64-bit
	if err := windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation,
		unsafe.Pointer(&pbi[0]), uint32(len(pbi)), nil); err != nil {
		return "", err
	}
	peb := binary.LittleEndian.Uint64(pbi[8:]) // PebBaseAddress
	params, err := readUint64(h, peb+0x20)     // PEB.ProcessParameters
	if err != nil {
		return "", err
	}
	var us [16]byte // RTL_USER_PROCESS_PARAMETERS.CurrentDirectory.DosPath
	if err := readMemory(h, params+0x38, us[:]); err != nil {
		return "", err
	}
	length := int(binary.LittleEndian.Uint16(us[0:]))
	buffer := binary.LittleEndian.Uint64(us[8:])
	if length == 0 || length%2 != 0 || length > 0x10000 || buffer == 0 {
		return "", errors.New("no working directory")
	}
	raw := make([]byte, length)
	if err := readMemory(h, buffer, raw); err != nil {
		return "", err
	}
	u := make([]uint16, length/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	return filepath.Clean(string(utf16.Decode(u))), nil
}

func readUint64(h windows.Handle, addr uint64) (uint64, error) {
	var b [8]byte
	if err := readMemory(h, addr, b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b[:]), nil
}

func readMemory(h windows.Handle, addr uint64, into []byte) error {
	if addr == 0 {
		return errors.New("null address")
	}
	var n uintptr
	if err := windows.ReadProcessMemory(h, uintptr(addr), &into[0], uintptr(len(into)), &n); err != nil {
		return err
	}
	if int(n) != len(into) {
		return errors.New("short read")
	}
	return nil
}
