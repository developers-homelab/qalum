package localport

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"strconv"
	"strings"
)

// parse.go reads the text the Linux and macOS listings come from. It is
// built everywhere, so the parsing is tested on every platform even though
// only one of them produces each format.

// procSocket is one LISTEN row of /proc/net/tcp or /proc/net/tcp6.
type procSocket struct {
	Addr  netip.Addr
	Port  int
	Inode uint64
}

// parseProcNetTCP reads /proc/net/tcp{,6} and keeps the LISTEN rows.
//
// The address is hex in the kernel's byte order, 32 bits at a time: on a
// little-endian machine 127.0.0.1 reads 0100007F. The port is plain
// big-endian hex.
func parseProcNetTCP(data []byte, littleEndian bool) []procSocket {
	var out []procSocket
	sc := bufio.NewScanner(bytes.NewReader(data))
	first := true
	for sc.Scan() {
		if first { // the header
			first = false
			continue
		}
		f := strings.Fields(sc.Text())
		if len(f) < 10 || f[3] != "0A" { // 0A is TCP_LISTEN
			continue
		}
		host, port, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		raw, err := hex.DecodeString(host)
		if err != nil || (len(raw) != 4 && len(raw) != 16) {
			continue
		}
		if littleEndian {
			for i := 0; i+4 <= len(raw); i += 4 {
				w := binary.LittleEndian.Uint32(raw[i:])
				binary.BigEndian.PutUint32(raw[i:], w)
			}
		}
		addr, ok := netip.AddrFromSlice(raw)
		if !ok {
			continue
		}
		p, err := strconv.ParseUint(port, 16, 16)
		if err != nil {
			continue
		}
		inode, err := strconv.ParseUint(f[9], 10, 64)
		if err != nil || inode == 0 {
			continue
		}
		out = append(out, procSocket{Addr: addr.Unmap(), Port: int(p), Inode: inode})
	}
	return out
}

// lsofProcess is one process in `lsof -F` output.
type lsofProcess struct {
	PID   int
	Name  string
	Files []lsofFile
}

type lsofFile struct {
	FD   string
	Type string // IPv4, IPv6, DIR, ...
	Name string
}

// parseLsof reads `lsof -F` output: a line per field, the first character
// naming it. p starts a process and f a file within it.
func parseLsof(data []byte) []lsofProcess {
	var out []lsofProcess
	var cur *lsofProcess
	var file *lsofFile
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		v := line[1:]
		switch line[0] {
		case 'p':
			pid, err := strconv.Atoi(v)
			if err != nil {
				cur, file = nil, nil
				continue
			}
			out = append(out, lsofProcess{PID: pid})
			cur, file = &out[len(out)-1], nil
		case 'c':
			if cur != nil {
				cur.Name = v
			}
		case 'f':
			if cur != nil {
				cur.Files = append(cur.Files, lsofFile{FD: v})
				file = &cur.Files[len(cur.Files)-1]
			}
		case 't':
			if file != nil {
				file.Type = v
			}
		case 'n':
			if file != nil {
				file.Name = v
			}
		}
	}
	return out
}

// lsofListenAddr reads an lsof network name: 127.0.0.1:5173, [::1]:5173,
// *:5173. typ tells which family a "*" is.
func lsofListenAddr(name, typ string) (netip.Addr, int, bool) {
	i := strings.LastIndex(name, ":")
	if i < 0 {
		return netip.Addr{}, 0, false
	}
	host, portText := name[:i], name[i+1:]
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return netip.Addr{}, 0, false
	}
	if host == "*" {
		if typ == "IPv6" {
			return netip.IPv6Unspecified(), port, true
		}
		return netip.IPv4Unspecified(), port, true
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return netip.Addr{}, 0, false
	}
	return addr.WithZone("").Unmap(), port, true
}
