package devices

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"text/template"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

//go:embed daemonset.yaml
var daemonSetTemplate string

var daemonSetTmpl = template.Must(template.New("daemonset").Parse(daemonSetTemplate))

// DaemonSetParams are the values of the Edge DaemonSet manifest.
type DaemonSetParams struct {
	Server    string // platform address, http:// or https://
	Image     string
	Namespace string // defaults to picus-edge
	Socket    string // container runtime socket on the node; empty leaves container collection off
}

var (
	imageRef  = regexp.MustCompile(`^[A-Za-z0-9._\-/:@]{1,255}$`)
	dns1123   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	socketRef = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

var (
	errDaemonSetServer    = errors.New("server must be an http:// or https:// address without credentials, query or fragment")
	errDaemonSetImage     = errors.New("image must be an image reference")
	errDaemonSetNamespace = errors.New("namespace must be a DNS-1123 label")
	errDaemonSetSocket    = errors.New("container_socket must be the absolute path of a socket inside a directory")
)

// RenderDaemonSet validates the parameters and renders the manifest. Free-form values reach the
// template as JSON strings, which are valid YAML scalars, so none can add YAML of its own.
func RenderDaemonSet(p DaemonSetParams) ([]byte, error) {
	server, err := url.Parse(p.Server)
	if err != nil || (server.Scheme != "http" && server.Scheme != "https") || server.Host == "" ||
		server.User != nil || server.RawQuery != "" || server.Fragment != "" || len(p.Server) > 255 {
		return nil, errDaemonSetServer
	}
	if !imageRef.MatchString(p.Image) {
		return nil, errDaemonSetImage
	}
	if p.Namespace == "" {
		p.Namespace = "picus-edge"
	}
	if len(p.Namespace) > 63 || !dns1123.MatchString(p.Namespace) {
		return nil, errDaemonSetNamespace
	}
	socketMount, socketMountType := "", "Directory"
	if p.Socket != "" {
		socketMount = path.Dir(p.Socket)
		if !socketRef.MatchString(p.Socket) || len(p.Socket) > 255 || strings.Contains(p.Socket, "..") || strings.HasSuffix(p.Socket, "/") || socketMount == "/" {
			return nil, errDaemonSetSocket
		}
		if socketMount == "/run" || socketMount == "/var/run" {
			socketMount, socketMountType = p.Socket, "Socket"
		}
	}
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	var out bytes.Buffer
	err = daemonSetTmpl.Execute(&out, map[string]any{
		"Server":          quote(strings.TrimRight(p.Server, "/")),
		"Insecure":        server.Scheme == "http",
		"Image":           quote(p.Image),
		"Namespace":       quote(p.Namespace),
		"Containers":      p.Socket != "",
		"Socket":          quote(p.Socket),
		"SocketMount":     quote(socketMount),
		"SocketMountType": socketMountType,
	})
	return out.Bytes(), err
}

func (m *Module) daemonSet(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if m.publicURL == "" || m.edgeImage == "" {
		httpapi.WriteErrorCode(w, http.StatusConflict, "devices.daemonset_not_configured", "生成清单前，需要先在 application.yaml 里配置 server.public_url（对外地址）；edge.image 留空时使用发布包推荐的 Edge 镜像，只有平台包里没有 Edge 版本时才需要填写")
		return
	}
	q := r.URL.Query()
	manifest, err := RenderDaemonSet(DaemonSetParams{Server: m.publicURL, Image: m.edgeImage, Namespace: q.Get("namespace"), Socket: q.Get("container_socket")})
	switch {
	case errors.Is(err, errDaemonSetServer):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.daemonset_server_invalid", "server 必须是 http:// 或 https:// 开头的平台地址")
	case errors.Is(err, errDaemonSetImage):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.daemonset_image_invalid", "image 必须是合法的镜像引用")
	case errors.Is(err, errDaemonSetNamespace):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.daemonset_namespace_invalid", "namespace 必须是合法的 Kubernetes 命名空间名")
	case errors.Is(err, errDaemonSetSocket):
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.daemonset_socket_invalid", "container_socket 必须是套接字文件的绝对路径，且不能直接在根目录下")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="picus-edge.yaml"`)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(manifest)
	}
}
