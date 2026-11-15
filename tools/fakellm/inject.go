package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// Injected failures, for checking how the platform retries a model call. Each scenario fails the
// first time a request (the same model and messages) comes, and answers it as the default model
// does when the same request comes again, as a retry sends it. Its "-always" variant fails every
// time, for checking that the retries run out.
type injection func(s *server, w http.ResponseWriter, req *chatRequest, rep reply, id string)

// alwaysSuffix makes an injection fail on every request.
const alwaysSuffix = "-always"

var injections = map[string]injection{
	// The stream stops after its first piece (a plain response before any of it).
	"picus-fake-cutoff": func(s *server, w http.ResponseWriter, req *chatRequest, rep reply, id string) {
		s.breakOff(w, req, rep, id)
	},
	// Throttled, asked to wait 2 seconds: within what the platform waits.
	"picus-fake-429-wait": throttled("2"),
	// Throttled, asked to wait 120 seconds: more than the platform waits, so it gives up.
	"picus-fake-429-long": throttled("120"),
	// Throttled without saying how long: the platform's own backoff.
	"picus-fake-429": throttled(""),
	"picus-fake-503": func(s *server, w http.ResponseWriter, req *chatRequest, rep reply, id string) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"message": "fake service unavailable", "type": "server_error"}})
	},
	// A normal end with neither text nor a tool call.
	"picus-fake-empty": func(s *server, w http.ResponseWriter, req *chatRequest, rep reply, id string) {
		if req.Stream {
			s.stream(context.Background(), w, req, reply{}, id, 0)
			return
		}
		s.plain(w, req, reply{}, id)
	},
}

// throttled answers 429 as a service that is rate limiting does, with retryAfter seconds in the
// Retry-After header when it is not "". The words avoid those of exhausted credit, which no wait helps.
func throttled(retryAfter string) injection {
	return func(s *server, w http.ResponseWriter, req *chatRequest, rep reply, id string) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": map[string]any{"message": "fake rate limit, slow down", "type": "rate_limit_exceeded"}})
	}
}

// injectionNames are the model names of the injected failures, both variants, in a stable order.
func injectionNames() []string {
	var names []string
	for name := range injections {
		names = append(names, name, name+alwaysSuffix)
	}
	sort.Strings(names)
	return names
}

func init() { modelNames = append(modelNames, injectionNames()...) }

// inject plays the injected failure of req's model when it is one and this request is to fail, and
// reports whether it did; the request is then answered.
func (s *server) inject(w http.ResponseWriter, req *chatRequest, rep reply, id string) bool {
	name, always := strings.CutSuffix(req.Model, alwaysSuffix)
	fail, ok := injections[name]
	if !ok || !always && !s.firstTime(req) {
		return false
	}
	fail(s, w, req, rep, id)
	return true
}

// firstTime reports whether this request (model and messages) is seen for the first time, and
// remembers it.
func (s *server) firstTime(req *chatRequest) bool {
	key, _ := json.Marshal(struct {
		Model    string
		Messages []reqMessage
	}{req.Model, req.Messages})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cut == nil {
		s.cut = map[string]bool{}
	}
	if s.cut[string(key)] {
		return false
	}
	s.cut[string(key)] = true
	return true
}
