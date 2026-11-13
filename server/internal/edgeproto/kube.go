package edgeproto

import (
	"net/url"
	"strings"
)

// A cluster whose API server only answers inside its own network is read through an Edge in that
// network:
//
//	kube.get   KubeGetParams -> KubeGetResult
//
// The Edge sends one GET to the API server its owner configured (--kube-api) with the credentials
// its owner gave it; the server never chooses the address and never sends credentials. Only the
// paths KubeReadable accepts are forwarded: lists of the resources the console shows, and a pod's
// log. Nothing that writes, streams, proxies or returns a Secret can be asked for.
const MethodKubeGet = "kube.get"

// Errors the Edge answers kube.get with. KubeErrUnreachable is followed by ": " and the dialer's text.
const (
	KubeErrNotConfigured = "kube_not_configured" // the Edge was started without --kube-api
	KubeErrNotAllowed    = "kube_path_not_allowed"
	KubeErrTooLarge      = "kube_response_too_large"
	KubeErrUnreachable   = "kube_unreachable"
)

const (
	// KubeMaxBody is the most the Edge reads of one API answer.
	KubeMaxBody = 16 << 20
	// KubeMaxFrameBody is the most it sends back (after gzip): a tunnel frame holds 1 MiB and the
	// body travels as base64 inside JSON.
	KubeMaxFrameBody = 700 << 10
)

type KubeGetParams struct {
	Path   string `json:"path"`            // "/api/v1/pods"
	Query  string `json:"query,omitempty"` // encoded: "limit=200&continue=..."
	Accept string `json:"accept,omitempty"`
}

// KubeGetResult is the API server's answer, whatever its status: a 403 is an answer, not an Edge error.
type KubeGetResult struct {
	Status      int    `json:"status"`
	ContentType string `json:"content_type,omitempty"`
	Gzip        bool   `json:"gzip,omitempty"` // Body is gzip-compressed
	Body        []byte `json:"body,omitempty"`
}

// kubeLists are the collections that may be listed, by API prefix.
var kubeLists = map[string][]string{
	"/api/v1":                    {"namespaces", "nodes", "pods", "services", "events"},
	"/apis/apps/v1":              {"deployments", "statefulsets", "daemonsets", "replicasets"},
	"/apis/batch/v1":             {"jobs", "cronjobs"},
	"/apis/networking.k8s.io/v1": {"ingresses"},
}

// KubeReadable reports whether a GET of path with query is one of the read-only requests the
// platform makes: /version, a list of a known collection (cluster-wide or in one namespace), or
// the log of one pod. Watches and followed logs are refused: the tunnel does not stream.
func KubeReadable(path string, query url.Values) bool {
	for _, key := range []string{"watch", "follow"} {
		if v := strings.ToLower(query.Get(key)); v != "" && v != "false" && v != "0" {
			return false
		}
	}
	if path == "/version" {
		return true
	}
	for prefix, collections := range kubeLists {
		rest, ok := strings.CutPrefix(path, prefix+"/")
		if !ok {
			continue
		}
		parts := strings.Split(rest, "/")
		for _, p := range parts {
			if p == "" || p == "." || p == ".." {
				return false
			}
		}
		listed := func(name string) bool {
			for _, c := range collections {
				if c == name {
					return true
				}
			}
			return false
		}
		switch {
		case len(parts) == 1: // /api/v1/pods
			return listed(parts[0])
		case len(parts) == 3 && parts[0] == "namespaces": // /api/v1/namespaces/<ns>/pods
			return parts[2] != "namespaces" && parts[2] != "nodes" && listed(parts[2])
		case len(parts) == 5 && parts[0] == "namespaces": // /api/v1/namespaces/<ns>/pods/<name>/log
			return prefix == "/api/v1" && parts[2] == "pods" && parts[4] == "log"
		}
		return false
	}
	return false
}
