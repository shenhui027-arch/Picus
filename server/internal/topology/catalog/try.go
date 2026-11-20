package catalog

import (
	"cmp"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	filecatalog "picus/internal/catalog"
)

type tryFunc func(*Catalog, json.RawMessage) (any, error)

var onTry atomic.Pointer[tryFunc]

// SetTry registers the discovery algorithm used to try a candidate catalog.
func SetTry(fn func(*Catalog, json.RawMessage) (any, error)) {
	hook := tryFunc(fn)
	if hook == nil {
		onTry.Store(nil)
		return
	}
	onTry.Store(&hook)
}

func trySite(root string, input json.RawMessage) (any, error) {
	hook := onTry.Load()
	if hook == nil {
		return nil, errors.New("组件识别试运行未注册")
	}
	// Read the staged files before starting a worker that may outlive the request.
	c, err := BuildSite(root)
	if err != nil {
		return nil, err
	}
	return filecatalog.RunTry(3*time.Second, func() (any, error) {
		return (*hook)(c, input)
	})
}

// Hit is a catalog feature matched by the trial input.
type Hit struct {
	Family string `json:"family"`
	Role   string `json:"role,omitempty"`
	Field  string `json:"field"`
	Value  string `json:"value"`
}

// Evidence lists all matching features, including features that lost recognition precedence.
// Process is the executable or main class used for recognition, after stripping paths and .exe.
func (c *Catalog) Evidence(process, image string, ports []int, labels map[string]string) []Hit {
	process = strings.ToLower(process)
	repository, fullRepository, name, tag := ImageParts(image)
	imageWords := SplitWords(name)
	processKey := strings.Join(SplitWords(process), "-")
	component := strings.TrimSpace(labels["picus.component"])
	labelFamily := c.ComponentFamily(strings.ToLower(component))
	labelRole := strings.TrimSpace(labels["picus.role"])
	hits := []Hit{}
	for _, f := range c.families {
		add := func(role, field, value string) {
			hits = append(hits, Hit{Family: f.Family, Role: role, Field: field, Value: value})
		}
		match := func(role string, features Match, declared []Port) {
			processRules(features, func(field, value string, rule processMatch, prefix bool) {
				if (!prefix && process == rule.name) || (prefix && rule.matchesPrefix(process, c.OwnTail)) {
					add(role, field, value)
				}
			})
			for _, value := range features.Image {
				if name != "" && name != "." && name != "/" && matchesImage(strings.ToLower(value), repository, fullRepository, name, tag) {
					add(role, "image", value)
				}
			}
			for _, port := range declared {
				if slices.Contains(ports, port.Port) {
					add(role, "port", strconv.Itoa(port.Port))
				}
			}
		}
		match("", f.Match, f.Ports)
		for _, r := range f.Roles {
			match(r.Role, r.Match, r.Ports)
			if f.Family == labelFamily && strings.EqualFold(labelRole, r.Role) {
				add(r.Role, "label", r.Role)
			}
		}
		if f.Family == labelFamily {
			value := f.Family
			if !strings.EqualFold(component, value) {
				for _, alias := range f.Aliases {
					if strings.EqualFold(alias, component) {
						value = alias
						break
					}
				}
			}
			add("", "label", value)
		}
		if f.Kind == Middleware {
			for _, value := range f.Aliases {
				words := SplitWords(strings.ToLower(value))
				if len(words) == 0 {
					continue
				}
				if processKey == strings.Join(words, "-") || containsWords(imageWords, words) {
					add("", "alias", value)
				}
			}
		}
	}
	slices.SortFunc(hits, func(a, b Hit) int {
		return cmp.Or(strings.Compare(a.Family, b.Family), strings.Compare(a.Role, b.Role),
			strings.Compare(a.Field, b.Field), strings.Compare(a.Value, b.Value))
	})
	return slices.Compact(hits)
}

func containsWords(words, phrase []string) bool {
	for i := 0; i+len(phrase) <= len(words); i++ {
		if slices.Equal(words[i:i+len(phrase)], phrase) {
			return true
		}
	}
	return false
}

// ImageParts splits an image into the operands used by Catalog.Image.
func ImageParts(ref string) (repository, fullRepository, name, tag string) {
	ref, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(ref)), "@")
	if i := strings.LastIndexByte(ref, ':'); i > strings.LastIndexByte(ref, '/') {
		ref, tag = ref[:i], ref[i+1:]
	}
	repository, fullRepository = ref, ref
	if first, rest, ok := strings.Cut(repository, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		repository = rest
	}
	if strings.HasPrefix(repository, "sha256") {
		repository = ""
	}
	return repository, fullRepository, path.Base(repository), tag
}
