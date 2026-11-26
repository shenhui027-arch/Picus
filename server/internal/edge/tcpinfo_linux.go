//go:build linux

package edge

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

const (
	diagInfoAttr    = 2       // INET_DIAG_INFO in linux/inet_diag.h
	diagEstablished = 1       // TCP_ESTABLISHED
	diagScanBytes   = 1 << 20 // per socket family
)

func readNamespacedTCPInfo(ctx context.Context, pid int32, link string, addr netip.Addr, record func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
	if pid == 0 {
		return readTCPInfo(ctx, addr, record)
	}
	type result struct {
		limited bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		restore := true
		defer func() {
			// If restoration failed, exit while locked so Go retires this thread.
			if restore {
				runtime.UnlockOSThread()
			}
		}()
		caps, err := threadCaps()
		if err != nil || caps.Effective&(1<<unix.CAP_SYS_ADMIN) == 0 {
			done <- result{err: errors.New("切换容器网络命名空间需要已有的 CAP_SYS_ADMIN")}
			return
		}
		original, err := unix.Open(fmt.Sprintf("/proc/self/task/%d/ns/net", unix.Gettid()), unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer unix.Close(original)
		target, err := unix.Open("/proc/"+pidPath(pid, "ns/net"), unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer unix.Close(target)
		var stat unix.Stat_t
		if err := unix.Fstat(target, &stat); err != nil {
			done <- result{err: err}
			return
		}
		if fmt.Sprintf("net:[%d]", stat.Ino) != link {
			done <- result{err: errors.New("容器进程的网络命名空间已变化")}
			return
		}
		if err := ctx.Err(); err != nil {
			done <- result{err: err}
			return
		}
		if err := unix.Setns(target, unix.CLONE_NEWNET); err != nil {
			done <- result{err: fmt.Errorf("切换容器网络命名空间：%w", err)}
			return
		}
		limited, err := readTCPInfo(ctx, addr, record)
		if restoreErr := unix.Setns(original, unix.CLONE_NEWNET); restoreErr != nil {
			restore = false
			err = fmt.Errorf("恢复 Edge 网络命名空间：%w", restoreErr)
		}
		done <- result{limited: limited, err: err}
	}()
	out := <-done
	return out.limited, out.err
}

func readTCPInfo(ctx context.Context, addr netip.Addr, record func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
	limited := false
	scanV4 := !addr.IsValid() || addr.Is4()
	if scanV4 {
		var err error
		limited, err = dumpTCPInfo(ctx, unix.AF_INET, record)
		if err != nil {
			return limited, err
		}
	}
	// An IPv4 connection can also be represented by an IPv4-mapped AF_INET6 socket.
	v6Limited, err := dumpTCPInfo(ctx, unix.AF_INET6, record)
	if scanV4 && errors.Is(err, unix.EAFNOSUPPORT) {
		return limited, nil
	}
	return limited || v6Limited, err
}

func dumpTCPInfo(ctx context.Context, family byte, record func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return false, err
	}
	defer unix.Close(fd)

	// One request on a new socket. The payload is inet_diag_req_v2 (56 bytes).
	const seq = 1
	req := make([]byte, unix.NLMSG_HDRLEN+56)
	binary.NativeEndian.PutUint32(req[:4], uint32(len(req)))
	binary.NativeEndian.PutUint16(req[4:6], unix.SOCK_DIAG_BY_FAMILY)
	binary.NativeEndian.PutUint16(req[6:8], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	binary.NativeEndian.PutUint32(req[8:12], seq)
	body := req[unix.NLMSG_HDRLEN:]
	body[0], body[1], body[2] = family, unix.IPPROTO_TCP, 1<<(diagInfoAttr-1)
	binary.NativeEndian.PutUint32(body[4:8], 1<<diagEstablished)
	if err := unix.Sendto(fd, req, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return false, err
	}

	buf := make([]byte, 64<<10)
	deadline, _ := ctx.Deadline()
	for received := 0; received < diagScanBytes; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		wait := max(1, int(time.Until(deadline).Milliseconds()))
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, wait)
		if err == unix.EINTR || err == nil && n == 0 {
			continue
		}
		if err != nil {
			return false, err
		}
		n, _, flags, from, err := unix.Recvmsg(fd, buf, nil, 0)
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err != nil {
			return false, err
		}
		if peer, ok := from.(*unix.SockaddrNetlink); !ok || peer.Pid != 0 || flags&unix.MSG_TRUNC != 0 || n < unix.NLMSG_HDRLEN {
			return false, errors.New("inet_diag 响应无效或被截断")
		}
		received += n
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return false, err
		}
		for _, msg := range msgs {
			if msg.Header.Seq != seq {
				return false, errors.New("inet_diag 响应序号不匹配")
			}
			if msg.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
				return true, nil
			}
			switch msg.Header.Type {
			case unix.NLMSG_DONE, unix.NLMSG_ERROR:
				if len(msg.Data) >= 4 {
					if code := int32(binary.NativeEndian.Uint32(msg.Data[:4])); code < 0 {
						return false, unix.Errno(-code)
					}
				}
				if msg.Header.Type == unix.NLMSG_DONE {
					return false, nil
				}
				return false, errors.New("inet_diag 请求未完成")
			case unix.SOCK_DIAG_BY_FAMILY:
				if local, remote, info, ok := parseTCPInfo(msg.Data); ok {
					record(local, remote, info)
				}
			default:
				return false, errors.New("inet_diag 响应类型不匹配")
			}
		}
	}
	return true, nil
}

// An inet_diag_msg has a 72-byte header followed by aligned attributes. Ports and
// addresses are in network order. The tcp_info counters are in native order.
func parseTCPInfo(data []byte) (local, remote netip.AddrPort, info edgeproto.TCPInfoSample, ok bool) {
	if len(data) < 72 || data[1] != diagEstablished {
		return
	}
	var src, dst netip.Addr
	switch data[0] {
	case unix.AF_INET:
		src = netip.AddrFrom4([4]byte(data[8:12]))
		dst = netip.AddrFrom4([4]byte(data[24:28]))
	case unix.AF_INET6:
		src = netip.AddrFrom16([16]byte(data[8:24])).Unmap()
		dst = netip.AddrFrom16([16]byte(data[24:40])).Unmap()
	default:
		return
	}
	for attrs := data[72:]; len(attrs) >= 4; {
		n := int(binary.NativeEndian.Uint16(attrs[:2]))
		aligned := (n + 3) &^ 3
		if n < 4 || aligned > len(attrs) {
			return
		}
		if binary.NativeEndian.Uint16(attrs[2:4]) == diagInfoAttr && n >= 4+104 {
			value := attrs[4:n]
			// Offsets of tcpi_rtt, tcpi_rttvar, tcpi_total_retrans and tcpi_min_rtt
			// in linux/tcp.h. Older kernels may omit the tail containing min_rtt.
			info.RTTUS = binary.NativeEndian.Uint32(value[68:72])
			info.RTTVarUS = binary.NativeEndian.Uint32(value[72:76])
			info.TotalRetrans = binary.NativeEndian.Uint32(value[100:104])
			if len(value) >= 152 {
				if rtt := binary.NativeEndian.Uint32(value[148:152]); rtt != math.MaxUint32 {
					info.MinRTTUS = rtt
				}
			}
			return netip.AddrPortFrom(src, binary.BigEndian.Uint16(data[4:6])), netip.AddrPortFrom(dst, binary.BigEndian.Uint16(data[6:8])), info, true
		}
		attrs = attrs[aligned:]
	}
	return
}
