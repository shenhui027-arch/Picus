package edge

import (
	"bytes"
	"path"
	"regexp"
	"strings"

	"picus/internal/edgeproto"
)

// A process without an OpenTelemetry identity may still say which service it is, in two places
// that need no instrumentation:
//
//   - the systemd unit it runs in, from /proc/<pid>/cgroup ("/system.slice/order.service" is
//     "order"); units of the system itself (sshd, cron, systemd-*, the container runtimes, ...) and
//     template instances' instance part are left out;
//   - for a JVM, spring.application.name on its command line (-Dspring.application.name=x or
//     --spring.application.name=x), else the name of the jar it runs without ".jar" and a trailing
//     version ("order-service-1.2.0.jar" is "order-service"); a generic jar name ("app.jar") says
//     nothing and is left out.
//
// Of the command line only those values are taken; the rest of it, which may carry passwords, is
// neither kept nor sent. Whether the process is a middleware rather than a service is the
// server's call, which knows the catalog.

const (
	cmdlineLimit = 32 << 10
	cgroupLimit  = 64 << 10
	// maxInferredName bounds an inferred name; a longer value is no name.
	maxInferredName = 128
)

var inferredName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// jarVersion is a version at the end of a jar's base name: "-1.2.0", "-v2", "_2.13-3.1.0",
// optionally with qualifiers such as "-SNAPSHOT", ".RELEASE" or "-rc1".
var jarVersion = regexp.MustCompile(`(?i)[-_](v?\d+(\.\d+)+|v\d+)([.-](snapshot|release|final|ga|m\d+|rc\d*|alpha\d*|beta\d*|b\d+|\d+))*$`)

// systemUnits are units of the operating system and its infrastructure, never a business service.
var systemUnits = map[string]bool{
	"accounts-daemon": true, "acpid": true, "anacron": true, "apparmor": true, "atd": true, "auditd": true,
	"avahi-daemon": true, "chronyd": true, "chrony": true, "containerd": true, "cri-docker": true,
	"crio": true, "cron": true, "crond": true, "cups": true, "dbus": true, "dbus-broker": true,
	"dnsmasq": true, "docker": true, "firewalld": true, "getty": true, "gssproxy": true,
	"haveged": true, "irqbalance": true, "iscsid": true, "k3s": true, "k3s-agent": true,
	"kube-proxy": true, "kubelet": true, "libvirtd": true, "lvm2-lvmetad": true, "multipathd": true,
	"networkd-dispatcher": true, "NetworkManager": true, "nscd": true, "ntpd": true, "ntp": true,
	"packagekit": true, "picus-edge": true, "podman": true, "polkit": true, "postfix": true,
	"rngd": true, "rpcbind": true, "rsyslog": true, "sendmail": true, "serial-getty": true,
	"smartd": true, "snapd": true, "ssh": true, "sshd": true, "sssd": true, "syslog-ng": true,
	"tuned": true, "udisks2": true, "unattended-upgrades": true, "upower": true, "user": true,
	"user-runtime-dir": true, "virtlogd": true, "wpa_supplicant": true, "ModemManager": true,
	"containerd-shim": true, "cloud-init": true, "qemu-guest-agent": true, "vmtoolsd": true,
	"open-vm-tools": true, "waagent": true, "walinuxagent": true, "google-guest-agent": true,
}

// systemUnitPrefixes are families of system units.
var systemUnitPrefixes = []string{"systemd-", "rke2-", "lvm2-", "nfs-", "cloud-", "getty", "dbus-", "snap."}

// genericJars are jar names that say nothing about the service ("app.jar" in a thousand images).
var genericJars = map[string]bool{
	"app": true, "application": true, "main": true, "server": true, "service": true, "boot": true,
	"run": true, "start": true, "launcher": true, "bootstrap": true, "runner": true, "java": true,
	"spring": true, "springboot": true, "spring-boot": true, "web": true, "api": true,
}

// inferred is the identity pid's systemd unit (when systemd is set) or JVM command line gives it,
// nil when neither names one. Read once per pid and observation.
func (s *serviceIdentities) inferred(pid int32, systemd bool) *edgeproto.ServiceIdentity {
	if pid <= 0 {
		return nil
	}
	if s.inferredCache == nil {
		s.inferredCache = map[inferredKey]*edgeproto.ServiceIdentity{}
	}
	k := inferredKey{pid, systemd}
	if identity, ok := s.inferredCache[k]; ok {
		return identity
	}
	var args []string
	if cmdline, err := s.proc.ReadFile(pidPath(pid, "cmdline"), cmdlineLimit); err == nil {
		args = splitCmdline(cmdline)
	}
	var unit string
	if systemd {
		if cgroup, err := s.proc.ReadFile(pidPath(pid, "cgroup"), cgroupLimit); err == nil {
			unit = systemdUnit(cgroup)
		}
	}
	identity := inferIdentity(args, unit)
	s.inferredCache[k] = identity
	return identity
}

type inferredKey struct {
	pid     int32
	systemd bool
}

// inferIdentity picks a JVM's spring.application.name first (what the service calls itself, and
// what OpenTelemetry's Java agent names it), then the systemd unit, then the JVM's jar.
func inferIdentity(args []string, unit string) *edgeproto.ServiceIdentity {
	spring, jar := jvmNames(args)
	switch {
	case spring != "":
		return &edgeproto.ServiceIdentity{Name: spring, Source: edgeproto.IdentitySourceJVM}
	case unit != "":
		return &edgeproto.ServiceIdentity{Name: unit, Source: edgeproto.IdentitySourceSystemd}
	case jar != "":
		return &edgeproto.ServiceIdentity{Name: jar, Source: edgeproto.IdentitySourceJVM}
	}
	return nil
}

// splitCmdline splits /proc/<pid>/cmdline at its NULs; a trailing NUL ends the last argument.
func splitCmdline(cmdline []byte) []string {
	cmdline = bytes.TrimRight(cmdline, "\x00")
	if len(cmdline) == 0 {
		return nil
	}
	parts := bytes.Split(cmdline, []byte{0})
	args := make([]string, len(parts))
	for i, p := range parts {
		args[i] = string(p)
	}
	return args
}

// jvmNames are a java command line's spring.application.name and its jar's service name, "" when
// args is no java command line or does not say.
func jvmNames(args []string) (spring, jar string) {
	if len(args) == 0 || path.Base(args[0]) != "java" {
		return "", ""
	}
	for _, a := range args[1:] {
		for _, prefix := range [...]string{"-Dspring.application.name=", "--spring.application.name="} {
			if value, ok := strings.CutPrefix(a, prefix); ok && spring == "" {
				spring = validInferredName(strings.TrimSpace(value))
			}
		}
	}
	if program := javaProgram(args); strings.HasSuffix(program, ".jar") {
		jar = jarServiceName(program)
	}
	return spring, jar
}

// jarServiceName is a jar's base name without ".jar" and a trailing version; "" for a generic name.
func jarServiceName(jar string) string {
	name := strings.TrimSuffix(path.Base(jar), ".jar")
	name = jarVersion.ReplaceAllString(name, "")
	if genericJars[strings.ToLower(name)] {
		return ""
	}
	return validInferredName(name)
}

// systemdUnit is the service unit a /proc/<pid>/cgroup file places the process in, without
// ".service" and a template's "@instance"; "" when it is in none, in a container, or in a unit of
// the system. The unified hierarchy ("0::") is read first, else systemd's own ("name=systemd").
func systemdUnit(cgroup []byte) string {
	if containerOfCgroup(cgroup) != "" {
		return ""
	}
	var unified, named string
	for _, line := range strings.Split(string(cgroup), "\n") {
		hierarchy, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		controllers, cgroupPath, ok := strings.Cut(rest, ":")
		if !ok {
			continue
		}
		switch {
		case hierarchy == "0" && controllers == "":
			unified = cgroupPath
		case controllers == "name=systemd":
			named = cgroupPath
		}
	}
	cgroupPath := unified
	if cgroupPath == "" || cgroupPath == "/" {
		cgroupPath = named
	}
	unit, ok := strings.CutSuffix(path.Base(strings.TrimSpace(cgroupPath)), ".service")
	if !ok {
		return ""
	}
	unit, _, _ = strings.Cut(unit, "@")
	if systemUnits[unit] {
		return ""
	}
	for _, prefix := range systemUnitPrefixes {
		if strings.HasPrefix(unit, prefix) {
			return ""
		}
	}
	return validInferredName(unit)
}

func validInferredName(name string) string {
	if len(name) > maxInferredName || !inferredName.MatchString(name) {
		return ""
	}
	return name
}
