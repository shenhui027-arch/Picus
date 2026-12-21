package rca

import (
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"picus/internal/logpattern"
)

func rankNovelLog(signal LogSignal) bool {
	return signal.Lines > 0 && (signal.Change == logpattern.ChangeNew || signal.Change == logpattern.ChangeSurge) && logpattern.Severe(logpattern.NormalizeLevel(signal.Level))
}

// rankLogPeer matches observed object identities instead of wording, since dependency errors use many log formats.
func rankLogPeer(message string, names []string, reporter string) []string {
	var peers []string
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' }
	for _, name := range names {
		if name == "" || name == reporter || strings.Contains(name, "→") {
			continue
		}
		for offset := 0; offset < len(message); {
			index := strings.Index(message[offset:], name)
			if index < 0 {
				break
			}
			start := offset + index
			end := start + len(name)
			left, right := false, false
			if start > 0 {
				r, _ := utf8.DecodeLastRuneInString(message[:start])
				left = word(r)
				if r == '.' && start > 1 {
					previous, _ := utf8.DecodeLastRuneInString(message[:start-1])
					left = word(previous)
				}
			}
			if end < len(message) {
				r, _ := utf8.DecodeRuneInString(message[end:])
				right = word(r)
				if r == '.' && end+1 < len(message) {
					next, _ := utf8.DecodeRuneInString(message[end+1:])
					right = word(next)
				}
			}
			if !left && !right {
				peers = append(peers, name)
				break
			}
			offset = end
		}
	}
	return peers
}

func rankAttributeLogs(objects map[string]ObjectSignals) {
	var names []string
	var identities []string
	for name := range objects {
		names = append(names, name)
		if objects[name].Kind == KindService || objects[name].Kind == KindDatastore || objects[name].Kind == KindHost {
			identities = append(identities, name)
		}
	}
	sort.Strings(names)
	sort.Strings(identities)
	templates := map[string][]LogSignal{}
	for _, name := range names {
		object := objects[name]
		if object.Templates != nil && templates[name] == nil {
			templates[name] = []LogSignal{}
		}
		for _, signal := range object.Templates {
			reporter := signal.Reporter
			if reporter == "" {
				reporter = name
			}
			targets := rankLogPeer(signal.Text, identities, reporter)
			if len(targets) == 0 {
				targets = []string{reporter}
			}
			for _, target := range targets {
				attributed := signal
				if target != reporter {
					attributed.Reporter = reporter
				}
				templates[target] = append(templates[target], attributed)
			}
		}
	}
	for _, name := range names {
		object := objects[name]
		object.Templates = templates[name]
		objects[name] = object
	}
}

// rankLogNear requires a new template within one detection interval, since a broad history window does not establish an independent local change.
func rankLogNear(signal LogSignal, onset time.Time) bool {
	if signal.FirstSeen.IsZero() || onset.IsZero() {
		return false
	}
	return !signal.FirstSeen.Before(onset.Add(-rankLogOnsetTolerance)) && !signal.FirstSeen.After(onset.Add(rankLogOnsetTolerance))
}
