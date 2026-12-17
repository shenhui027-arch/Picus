package edge

import (
	"bytes"
	"errors"
	"net/url"
	"os"
	"path"
	"strings"

	"picus/internal/edgeproto"
)

// A process's OpenTelemetry identity tells the server where a traced service runs. From
// /proc/<pid>/environ the Edge reads OTEL_SERVICE_NAME, OTEL_RESOURCE_ATTRIBUTES and the four
// OTLP endpoint settings. It reports only the parsed identity and sanitized endpoint authorities.
// Reading another user's environ takes the same CAP_SYS_PTRACE as resolving its sockets.
//
// For Java processes, the corresponding OpenTelemetry system properties among the JVM options
// take precedence over their matching environment variables.

const (
	// environLimit is how much of one environ file is read; entries past it are not seen.
	environLimit = 1 << 20
	// containerIdentityProcesses is how many of a container's processes, lowest pid first, are
	// asked for an identity before giving up.
	containerIdentityProcesses = 8
)

// serviceIdentities reads each process's identity once per observation.
type serviceIdentities struct {
	proc  procReader
	cache map[int32]*edgeproto.ServiceIdentity
	// inferredCache holds the identities inferred for processes without one (inferidentity.go).
	inferredCache map[inferredKey]*edgeproto.ServiceIdentity
	// cmdlines are the command lines read so far, nil for one that could not be read.
	cmdlines map[int32][]string
	// denied is the first permission error: those processes are missing an identity.
	denied error
}

func newServiceIdentities(proc procReader) *serviceIdentities {
	return &serviceIdentities{proc: proc, cache: map[int32]*edgeproto.ServiceIdentity{}}
}

// of is the identity of pid, nil when it has none, pid is 0, or neither its environ nor its JVM
// options name one. A permission error on environ is remembered in denied; any other error (the
// process has exited) is not.
func (s *serviceIdentities) of(pid int32) *edgeproto.ServiceIdentity {
	if pid <= 0 {
		return nil
	}
	if identity, ok := s.cache[pid]; ok {
		return identity
	}
	var name, attrs string
	environ, err := s.proc.ReadFile(pidPath(pid, "environ"), environLimit)
	if err == nil {
		name, attrs = environOTel(environ)
	} else {
		environ = nil
		if s.denied == nil && errors.Is(err, os.ErrPermission) {
			s.denied = err
		}
	}
	args := s.args(pid)
	if propName, propAttrs, ok := jvmOTel(args); ok {
		if propName != "" {
			name = propName
		}
		if propAttrs != nil {
			attrs = *propAttrs
		}
	}
	identity := identityFrom(name, attrs)
	if identity != nil {
		identity.OTLPTargets = otlpTargets(environ, args)
	}
	s.cache[pid] = identity
	return identity
}

// args is pid's command line, read once; nil when it cannot be read.
func (s *serviceIdentities) args(pid int32) []string {
	if args, ok := s.cmdlines[pid]; ok {
		return args
	}
	if s.cmdlines == nil {
		s.cmdlines = map[int32][]string{}
	}
	var args []string
	if cmdline, err := s.proc.ReadFile(pidPath(pid, "cmdline"), cmdlineLimit); err == nil {
		args = splitCmdline(cmdline)
	}
	s.cmdlines[pid] = args
	return args
}

// jvmOTel is the OpenTelemetry identity among a java command line's JVM options (before its main
// class or jar): otel.service.name, blank when unset or blank, and otel.resource.attributes, nil
// when unset. ok is false for no java command line.
func jvmOTel(args []string) (name string, attrs *string, ok bool) {
	if len(args) == 0 || path.Base(args[0]) != "java" {
		return "", nil, false
	}
	for _, a := range jvmOptions(args) {
		if value, found := strings.CutPrefix(a, "-Dotel.service.name="); found {
			name = strings.TrimSpace(value)
		} else if value, found := strings.CutPrefix(a, "-Dotel.resource.attributes="); found {
			attrs = &value
		}
	}
	return name, attrs, true
}

// otlpTargets reports one configured authority per signal in traces, metrics, logs order.
func otlpTargets(environ []byte, args []string) [3]edgeproto.OTLPTarget {
	settings := [...]struct {
		env, jvm         string
		endpoint, source string
	}{
		{env: "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=", jvm: "-Dotel.exporter.otlp.traces.endpoint="},
		{env: "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=", jvm: "-Dotel.exporter.otlp.metrics.endpoint="},
		{env: "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=", jvm: "-Dotel.exporter.otlp.logs.endpoint="},
		{env: "OTEL_EXPORTER_OTLP_ENDPOINT=", jvm: "-Dotel.exporter.otlp.endpoint="},
	}
	for len(environ) > 0 {
		entry, rest, complete := bytes.Cut(environ, []byte{0})
		if !complete {
			break
		}
		for i := range settings {
			setting := &settings[i]
			if value, ok := bytes.CutPrefix(entry, []byte(setting.env)); ok {
				setting.endpoint = edgeproto.SafeOTLPEndpoint(string(value))
				setting.source = "env"
				break
			}
		}
		environ = rest
	}
	if len(args) > 0 && path.Base(args[0]) == "java" {
		options := jvmOptions(args)
		for i := 0; i < len(options); i++ {
			option := options[i]
			if javaValueOptions[option] {
				i++ // skip the launcher option's operand
				continue
			}
			for j := range settings {
				setting := &settings[j]
				if value, ok := strings.CutPrefix(option, setting.jvm); ok {
					setting.endpoint = edgeproto.SafeOTLPEndpoint(value)
					setting.source = "jvm"
					break
				}
			}
		}
	}
	var targets [3]edgeproto.OTLPTarget
	for i, signal := range [...]string{"traces", "metrics", "logs"} {
		setting, scope := settings[i], "signal"
		// Only an absent setting inherits the global endpoint.
		if setting.source == "" {
			setting, scope = settings[3], "global"
		}
		if setting.endpoint != "" {
			targets[i] = edgeproto.OTLPTarget{
				Signal: signal, Endpoint: setting.endpoint, Source: setting.source, Scope: scope,
			}
		}
	}
	return targets
}

// jvmOptions are a java command line's options to the JVM: the arguments before the main class,
// -jar, -m or --module; what follows are the program's own.
func jvmOptions(args []string) []string {
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-jar" || a == "-m" || a == "--module" || strings.HasPrefix(a, "--module="):
			return args[1:i]
		case javaValueOptions[a]:
			i++
		case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "@"):
		default:
			return args[1:i]
		}
	}
	return args[min(1, len(args)):]
}

// listener is the identity of a listening process: its OpenTelemetry one, else one inferred
// from its systemd unit or JVM command line.
func (s *serviceIdentities) listener(pid int32) *edgeproto.ServiceIdentity {
	if identity := s.of(pid); identity != nil {
		return identity
	}
	return s.inferred(pid, true)
}

// container is the identity of the first of members (lowest pid first, at most
// containerIdentityProcesses of them) that has one; failing that, the first one inferred from a
// JVM command line among them (a container's processes run in no systemd unit of their own).
func (s *serviceIdentities) container(members []int32) *edgeproto.ServiceIdentity {
	members = members[:min(len(members), containerIdentityProcesses)]
	for _, pid := range members {
		if identity := s.of(pid); identity != nil {
			return identity
		}
	}
	for _, pid := range members {
		if identity := s.inferred(pid, false); identity != nil {
			return identity
		}
	}
	return nil
}

// parseServiceIdentity picks the identity out of an environ file (NUL-separated KEY=value
// entries; a last entry without its NUL, as a cut read leaves it, is ignored). Only entries whose
// key is exactly OTEL_SERVICE_NAME or OTEL_RESOURCE_ATTRIBUTES are split; the rest are skipped.
//
// The name is OTEL_SERVICE_NAME when non-blank, else service.name of OTEL_RESOURCE_ATTRIBUTES.
// OTEL_RESOURCE_ATTRIBUTES is "key=value,key=value" with percent-encoded values (decoded with
// url.PathUnescape, the raw value kept when that fails), keys and values trimmed; of it only
// service.name, service.namespace, deployment.environment.name and deployment.environment
// (the first wins over the second) are kept. No name means nil, whatever else is set. Each
// field is cut to edgeproto.MaxContainerString bytes on a UTF-8 boundary (capContainerString).
func parseServiceIdentity(environ []byte) *edgeproto.ServiceIdentity {
	return identityFrom(environOTel(environ))
}

// environOTel are the values of OTEL_SERVICE_NAME (trimmed) and OTEL_RESOURCE_ATTRIBUTES in an
// environ file; the rest of it is skipped.
func environOTel(environ []byte) (name, attrs string) {
	namePrefix := []byte("OTEL_SERVICE_NAME=")
	attrsPrefix := []byte("OTEL_RESOURCE_ATTRIBUTES=")
	entries := bytes.Split(environ, []byte{0})
	for _, entry := range entries[:len(entries)-1] {
		switch {
		case bytes.HasPrefix(entry, namePrefix):
			name = strings.TrimSpace(string(entry[len(namePrefix):]))
		case bytes.HasPrefix(entry, attrsPrefix):
			attrs = string(entry[len(attrsPrefix):])
		}
	}
	return name, attrs
}

// identityFrom is the identity a service name and resource attributes give, as parseServiceIdentity
// describes it.
func identityFrom(name, attrs string) *edgeproto.ServiceIdentity {
	var attrName, namespace, environment, legacyEnvironment string
	for _, attr := range strings.Split(attrs, ",") {
		key, value, ok := strings.Cut(attr, "=")
		if !ok {
			continue
		}
		var field *string
		switch strings.TrimSpace(key) {
		case "service.name":
			field = &attrName
		case "service.namespace":
			field = &namespace
		case "deployment.environment.name":
			field = &environment
		case "deployment.environment":
			field = &legacyEnvironment
		default:
			continue
		}
		value = strings.TrimSpace(value)
		if decoded, err := url.PathUnescape(value); err == nil {
			value = strings.TrimSpace(decoded)
		}
		*field = value
	}
	if name == "" {
		name = attrName
	}
	if name == "" {
		return nil
	}
	if environment == "" {
		environment = legacyEnvironment
	}
	return &edgeproto.ServiceIdentity{
		Name:        capContainerString(name),
		Namespace:   capContainerString(namespace),
		Environment: capContainerString(environment),
	}
}
