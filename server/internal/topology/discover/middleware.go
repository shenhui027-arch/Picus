package discover

import (
	"path"
	"slices"
	"strings"

	"picus/internal/topology/catalog"
)

// EphemeralPortFloor is the lower bound of Linux's default ephemeral port range.
const EphemeralPortFloor = 32768

// DefaultPort reports whether port is a default listening port of subtype.
func DefaultPort(subtype string, port int) bool {
	return catalog.Active().DefaultPort(subtype, port)
}

// Roles a listening process can be recognized as.
const (
	RoleMiddleware   = catalog.Middleware // the middleware itself
	RoleCollector    = catalog.Collector  // collects another program's metrics or logs (an exporter, an agent)
	RoleTool         = catalog.Tool       // a client, console or management interface of a middleware
	RoleUnidentified = "unidentified"     // one signal points at a middleware, not enough to say it is one
)

// recognizedAt is the score at which a process is taken for a middleware. A specific executable or
// main class scores 2 on its own. An explicit component image can identify its listening process
// on a custom port. Weak names, default ports and other images score 1 each and need corroboration;
// a default port alone never names a family.
const recognizedAt = 2

// ListenerSignals is what is known about a listening socket's process.
type ListenerSignals struct {
	Process string // the process name, or a JVM's main class or jar
	Port    int    // the port as the process itself listens (inside its container)
	Image   string // the container image, "" for a process of the host
}

// Recognition is what a listening process was recognized as. Role is "" when nothing points at
// a middleware.
type Recognition struct {
	Role     string
	Subtype  string // RoleMiddleware: what it is; RoleUnidentified: the candidate
	Monitors string // RoleCollector, RoleTool: the middleware it is about, "" when its name does not say
	Score    int
	Identity string // label, process, image or exporter
	display  string
}

// declaredComponent uses only labels from the process's container.
func declaredComponent(c *catalog.Catalog, labels map[string]string) (Recognition, bool) {
	component := strings.TrimSpace(labels["picus.component"])
	if component == "" {
		return Recognition{}, false
	}
	family := c.ComponentFamily(strings.ToLower(component))
	rec := Recognition{Role: RoleMiddleware, Identity: "label", Score: recognizedAt}
	if family == "" {
		rec.Subtype = strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
				return r
			}
			return '-'
		}, strings.ToLower(component))
		rec.display = component
		return rec, false
	}
	rec.Subtype = family
	role := strings.TrimSpace(labels["picus.role"])
	if role == "" {
		return rec, false
	}
	subtype, ok := c.ComponentRole(family, role)
	rec.Subtype = subtype
	return rec, !ok
}

// RecognizeListener weighs the independent signals about a listening process. Programs around a
// middleware (collectors, tools) are told apart first, by the words in their names: their names
// also carry the middleware's ("kafka_exporter", "kafka-ui") and must not count for it.
func RecognizeListener(s ListenerSignals) Recognition {
	return recognizeProcess(catalog.Active(), s.Process, s.Image, []int{s.Port})
}

func recognizeProcess(c *catalog.Catalog, process, image string, ports []int) Recognition {
	p := normProcess(process)
	repository, fullRepository, img, tag := catalog.ImageParts(image)
	if img == "." || img == "/" {
		img = ""
	}
	declaredImage, imageSubtype := c.Image(repository, fullRepository, img, tag)
	imageFamily, explicitImage := declaredImage, c.Kind(declaredImage) == catalog.Middleware
	if !explicitImage {
		imageFamily = subtypeIn(c, catalog.SplitWords(img))
		imageSubtype = ""
	}
	if rec := namedRole(c, p, img, imageFamily); rec.Role != "" {
		return rec
	}
	processFamily, processStrong := c.ProcessFamily(p, nil)
	for _, family := range [...]string{processFamily, declaredImage} {
		if kind := c.Kind(family); (kind == RoleCollector || kind == RoleTool) &&
			(family == declaredImage || processStrong) {
			return Recognition{Role: kind, Monitors: subtypeIn(c, catalog.SplitWords(p+" "+img))}
		}
	}

	if family, subtype := c.ProcessRole(p, ports); subtype != "" {
		score := recognizedAt
		if family == imageFamily {
			score++
		}
		return Recognition{Role: RoleMiddleware, Subtype: subtype, Score: score, Identity: "process"}
	}
	nameSubtype, strong, named := nameSignal(c, p)
	if strong && nameSubtype != imageFamily {
		return Recognition{Role: RoleMiddleware, Subtype: c.PortRole(nameSubtype, ports), Score: recognizedAt, Identity: "process"}
	}

	score := map[string]int{}
	if named {
		score[nameSubtype]++
		if strong {
			score[nameSubtype]++
		}
	}
	if imageFamily != "" {
		score[imageFamily]++
		if explicitImage && !named && slices.ContainsFunc(ports, func(port int) bool { return port > 0 }) {
			score[imageFamily]++
		}
	}
	family, top := "", 0
	for candidate, n := range score {
		// A default port corroborates a name or an image; it never names a family on its own.
		if hasDefaultPort(c, candidate, ports) {
			n++
		}
		if n > top || (n == top && candidate < family) {
			family, top = candidate, n
		}
	}
	if top >= recognizedAt {
		subtype, identity := c.PortRole(family, ports), "process"
		if family == imageFamily && !(named && nameSubtype == family) {
			identity = "image"
		}
		if imageSubtype != "" && family == imageFamily {
			subtype, identity = imageSubtype, "image"
		}
		return Recognition{Role: RoleMiddleware, Subtype: subtype, Score: top, Identity: identity}
	}
	if top > 0 {
		return Recognition{Role: RoleUnidentified, Subtype: family, Score: top}
	}
	return Recognition{}
}

func hasDefaultPort(c *catalog.Catalog, subtype string, ports []int) bool {
	return slices.ContainsFunc(ports, func(port int) bool { return c.DefaultPort(subtype, port) })
}

// CollectorProcess recognizes product names that can identify a collector without a listener.
func CollectorProcess(process, image string) bool {
	c := catalog.Active()
	p := normProcess(process)
	repository, fullRepository, img, tag := catalog.ImageParts(image)
	if c.CollectorProduct(p, img) {
		return true
	}
	if family, strong := c.ProcessFamily(p, nil); strong && c.Kind(family) == catalog.Collector {
		return true
	}
	family, _ := c.Image(repository, fullRepository, img, tag)
	return c.Kind(family) == catalog.Collector
}

func namedRole(c *catalog.Catalog, process, image, imageFamily string) Recognition {
	for i, name := range [...]string{process, image} {
		words := catalog.SplitWords(name)
		role := ""
		for i, w := range words {
			switch {
			case c.CollectorWord(w) || c.CollectorWordSuffix(w) ||
				(i > 0 && c.CollectorWord(words[i-1]+"-"+w)):
				role = RoleCollector
			case c.ToolWord(w) && role == "":
				role = RoleTool
			}
		}
		if role == "" {
			continue
		}
		monitors := subtypeIn(c, words)
		if monitors == "" && i == 1 {
			monitors = imageFamily
		}
		// A collector may watch the machine itself; a tool is one only for a middleware it names.
		if role == RoleCollector || monitors != "" {
			return Recognition{Role: role, Monitors: monitors}
		}
	}
	return Recognition{}
}

func normProcess(process string) string {
	p := strings.ToLower(strings.TrimSpace(process))
	p = path.Base(strings.ReplaceAll(p, `\`, "/"))
	p = strings.TrimSuffix(p, ".exe")
	if p == "." || p == "/" {
		return ""
	}
	return p
}

// InfrastructureProcess recognizes host daemons that may inherit telemetry identity without
// being application services.
func InfrastructureProcess(process string) bool {
	c := catalog.Active()
	family, strong := c.ProcessFamily(normProcess(process), nil)
	return strong && c.Kind(family) == catalog.InfraDaemon
}

// nameSignal scores process evidence independently of the image and listening ports.
func nameSignal(c *catalog.Catalog, p string) (subtype string, strong, ok bool) {
	if _, subtype := c.ProcessRole(p, nil); subtype != "" {
		return subtype, true, true
	}
	family, strong := c.ProcessFamily(p, c.OwnTail)
	if c.Kind(family) == catalog.Middleware {
		return family, strong, true
	}
	if family := c.ExplicitAlias(p); family != "" {
		return family, false, true
	}
	return "", false, false
}

// subtypeIn is the middleware named by the words, or empty when none matches.
func subtypeIn(c *catalog.Catalog, words []string) string {
	for i, w := range words {
		if subtype, _, ok := nameSignal(c, w); ok {
			return c.RoleFamily(subtype)
		}
		if family := c.Alias(words[i:]); family != "" {
			return family
		}
	}
	return ""
}
