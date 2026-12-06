package edge

import (
	"bytes"
	"errors"
	"net/url"
	"os"
	"strings"

	"picus/internal/edgeproto"
)

// The OpenTelemetry identity of a process, from its environment, so the server can tell which
// process or container a traced service runs in. Of /proc/<pid>/environ only two variables are
// looked at, OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES; every other entry is skipped
// unread, and nothing of the file is logged, kept or reported beyond the parsed identity. Reading
// another user's environ takes the same CAP_SYS_PTRACE as resolving its sockets; a process that
// cannot be read or has gone is skipped.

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
	// denied is the first permission error: those processes are missing an identity.
	denied error
}

func newServiceIdentities(proc procReader) *serviceIdentities {
	return &serviceIdentities{proc: proc, cache: map[int32]*edgeproto.ServiceIdentity{}}
}

// of is the identity of pid, nil when it has none, pid is 0, or its environ cannot be read.
// A permission error is remembered in denied; any other error (the process has exited) is not.
func (s *serviceIdentities) of(pid int32) *edgeproto.ServiceIdentity {
	if pid <= 0 {
		return nil
	}
	if identity, ok := s.cache[pid]; ok {
		return identity
	}
	var identity *edgeproto.ServiceIdentity
	environ, err := s.proc.ReadFile(pidPath(pid, "environ"), environLimit)
	if err == nil {
		identity = parseServiceIdentity(environ)
	} else if s.denied == nil && errors.Is(err, os.ErrPermission) {
		s.denied = err
	}
	s.cache[pid] = identity
	return identity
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
	namePrefix := []byte("OTEL_SERVICE_NAME=")
	attrsPrefix := []byte("OTEL_RESOURCE_ATTRIBUTES=")
	var name, attrs string
	entries := bytes.Split(environ, []byte{0})
	for _, entry := range entries[:len(entries)-1] {
		switch {
		case bytes.HasPrefix(entry, namePrefix):
			name = strings.TrimSpace(string(entry[len(namePrefix):]))
		case bytes.HasPrefix(entry, attrsPrefix):
			attrs = string(entry[len(attrsPrefix):])
		}
	}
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
