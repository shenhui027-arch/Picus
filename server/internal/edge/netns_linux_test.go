//go:build linux

package edge

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	psnet "github.com/shirou/gopsutil/v4/net"
	"golang.org/x/sys/unix"
)

func TestJavaProgram(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"java", "-Xmx1G", "-server", "-cp", "/opt/kafka/libs/*", "kafka.Kafka", "config/server.properties"}, "kafka.Kafka"},
		{[]string{"/usr/bin/java", "-Dzookeeper.log.dir=/x", "-classpath", "a.jar:b.jar", "org.apache.zookeeper.server.quorum.QuorumPeerMain", "zoo.cfg"}, "org.apache.zookeeper.server.quorum.QuorumPeerMain"},
		{[]string{"java", "-jar", "/srv/app/billing-1.2.jar", "--spring.datasource.password=secret"}, "billing-1.2.jar"},
		{[]string{"java", "--add-opens", "java.base/java.lang=ALL-UNNAMED", "-m", "org.example.server/org.example.Main"}, "org.example.Main"},
		{[]string{"java", "--module=org.example.server/org.example.Main"}, "org.example.Main"},
		{[]string{"java", "@/etc/app/jvm.options", "com.example.App"}, "com.example.App"},
		{[]string{"java", "-version"}, ""},
		{[]string{"java", "-cp", "x", "password=hunter2"}, ""},
		{[]string{"java"}, ""},
	} {
		if got := javaProgram(c.args); got != c.want {
			t.Errorf("%q: %q, want %q", c.args, got, c.want)
		}
	}
}

func TestContainerOfCgroup(t *testing.T) {
	id := strings.Repeat("0123456789abcdef", 4)
	for cgroup, want := range map[string]string{
		"12:memory:/docker/" + id + "\n1:name=systemd:/docker/" + id + "\n":                                 id, // Docker, cgroup v1
		"0::/system.slice/docker-" + id + ".scope\n":                                                        id, // Docker with systemd, cgroup v2
		"0::/machine.slice/libpod-" + id + ".scope/container\n":                                             id, // Podman
		"0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod1.slice/crio-" + id + ".scope\n": id, // CRI-O
		"11:cpu:/kubepods/besteffort/pod5c1d/" + id + "\n":                                                  id, // containerd under Kubernetes
		"0::/system.slice/redis.service\n":                                                                  "", // a host service
		"0::/user.slice/user-1000.slice/session-3.scope\n":                                                  "",
	} {
		if got := containerOfCgroup([]byte(cgroup)); got != want {
			t.Errorf("%q: %q, want %q", cgroup, got, want)
		}
	}
}

func TestParseSocketTable(t *testing.T) {
	tcp := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 00000000:18EB 00000000:0000 0A 00000000:00000000 00:00000000 00000000   999        0 4242 1 0 100 0 0 10 0\n" +
		"   1: 0100007F:1F90 0100007F:D431 01 00000000:00000000 00:00000000 00000000   999        0 4243 1 0 20 4 30 10 -1\n"
	got := parseSocketTable([]byte(tcp), "tcp")
	if len(got) != 2 || got[0].status != "LISTEN" || got[0].lport != 6379 || got[0].local != netip.IPv4Unspecified() || got[0].inode != "4242" ||
		got[1].status != "ESTABLISHED" || got[1].local.String() != "127.0.0.1" || got[1].rport != 54321 {
		t.Fatalf("tcp: %+v", got)
	}
	tcp6 := "header\n   0: 00000000000000000000000001000000:0CEA 00000000000000000000000000000000:0000 0A 0 0 0 0 0 0 0 77 1\n"
	if got := parseSocketTable([]byte(tcp6), "tcp"); len(got) != 1 || got[0].local.String() != "::1" || got[0].lport != 3306 {
		t.Fatalf("tcp6: %+v", got)
	}
}

// What it takes to see which process holds another user's listening socket, the way CollectTopology
// reads it: a process of nobody listens; the observer runs as another unprivileged user with some
// capabilities. Only CAP_SYS_PTRACE and CAP_DAC_READ_SEARCH together resolve the owner. It needs
// root and both capabilities in the bounding set (docker run --cap-add SYS_PTRACE --cap-add
// DAC_READ_SEARCH), so it skips elsewhere.
func TestListenerOwnersNeedPtraceAndReadSearch(t *testing.T) {
	switch os.Getenv("PICUS_TEST_LISTENER") {
	case "listen":
		if err := RunAs("nobody", false); err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		fmt.Println(l.Addr().(*net.TCPAddr).Port)
		time.Sleep(time.Minute)
		os.Exit(0)
	case "observe":
		if err := RunAs("daemon", false); err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		var mask uint32
		for _, c := range strings.Split(os.Getenv("PICUS_TEST_CAPS"), ",") {
			if n, err := strconv.Atoi(c); err == nil {
				mask |= 1 << n
			}
		}
		hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
		var data [2]unix.CapUserData
		if err := unix.Capget(&hdr, &data[0]); err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		data[0].Permitted &= mask
		data[0].Effective, data[1].Permitted, data[1].Effective = data[0].Permitted, 0, 0
		if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0); errno != 0 {
			fmt.Println("error:", errno)
			os.Exit(1)
		}
		port, _ := strconv.Atoi(os.Getenv("PICUS_TEST_PORT"))
		stats, err := psnet.ConnectionsWithContext(context.Background(), "inet")
		if err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		for _, s := range stats {
			if s.Status == "LISTEN" && int(s.Laddr.Port) == port {
				fmt.Println(s.Pid)
				os.Exit(0)
			}
		}
		fmt.Println("error: not listed")
		os.Exit(1)
	}
	status, _ := os.ReadFile("/proc/self/status")
	bounding := capsOf(string(status))["CapBnd"]
	if os.Geteuid() != 0 || bounding&(1<<unix.CAP_SYS_PTRACE) == 0 || bounding&(1<<unix.CAP_DAC_READ_SEARCH) == 0 {
		t.Skip("needs root with CAP_SYS_PTRACE and CAP_DAC_READ_SEARCH")
	}
	listener := exec.Command(os.Args[0], "-test.run=^TestListenerOwnersNeedPtraceAndReadSearch$")
	listener.Env = append(os.Environ(), "PICUS_TEST_LISTENER=listen")
	out, err := listener.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Process.Kill(); _ = listener.Wait() }()
	port, _ := bufio.NewReader(out).ReadString('\n')
	port = strings.TrimSpace(port)
	if _, err := strconv.Atoi(port); err != nil {
		t.Fatalf("listener: %q", port)
	}
	want := strconv.Itoa(listener.Process.Pid)
	for name, c := range map[string]struct{ caps, want string }{
		"none":                {"", "0"},
		"CAP_SYS_PTRACE":      {strconv.Itoa(unix.CAP_SYS_PTRACE), "0"},
		"CAP_DAC_READ_SEARCH": {strconv.Itoa(unix.CAP_DAC_READ_SEARCH), "0"},
		"both":                {fmt.Sprintf("%d,%d", unix.CAP_SYS_PTRACE, unix.CAP_DAC_READ_SEARCH), want},
	} {
		observer := exec.Command(os.Args[0], "-test.run=^TestListenerOwnersNeedPtraceAndReadSearch$")
		observer.Env = append(os.Environ(), "PICUS_TEST_LISTENER=observe", "PICUS_TEST_CAPS="+c.caps, "PICUS_TEST_PORT="+port)
		got, err := observer.Output()
		if err != nil {
			t.Fatalf("%s: %v %s", name, err, got)
		}
		if strings.TrimSpace(string(got)) != c.want {
			t.Errorf("%s: owner %s, want %s", name, strings.TrimSpace(string(got)), c.want)
		}
	}
}
