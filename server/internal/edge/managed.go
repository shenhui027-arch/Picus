package edge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"picus/internal/edgeproto"
)

// ManagedConfig is what the owner declared at install time; the zero value declares nothing.
type ManagedConfig struct {
	RulesDir    string // --managed-prometheus-rules-dir
	RulesReload string // --managed-prometheus-reload
	AMFile      string // --managed-alertmanager-file
	AMReload    string // --managed-alertmanager-reload
}

// ResolveManaged validates the declared paths and loopback reload URLs without touching the filesystem.
func ResolveManaged(rulesDir, rulesReload, amFile, amReload string) (ManagedConfig, error) {
	resolve := func(file, reload, pathFlag, reloadFlag, defaultReload string) (string, error) {
		if file == "" {
			if reload != "" {
				return "", fmt.Errorf("%s 需要同时指定 %s", reloadFlag, pathFlag)
			}
			return "", nil
		}
		if !path.IsAbs(file) || path.Clean(file) != file || strings.ContainsRune(file, 0) {
			return "", fmt.Errorf("%s 必须是规范的绝对路径，且不能含 NUL", pathFlag)
		}
		if reload == "" {
			return defaultReload, nil
		}
		u, err := url.Parse(reload)
		if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil &&
			u.RawQuery == "" && !u.ForceQuery && !strings.Contains(reload, "#") {
			host := u.Hostname()
			ip, _ := netip.ParseAddr(host)
			if strings.EqualFold(host, "localhost") || host == "::1" || (ip.Is4() && ip.IsLoopback()) {
				return reload, nil
			}
		}
		return "", fmt.Errorf("%s 必须是本机回环地址的 HTTP(S) URL，且不能含用户信息、查询参数或片段", reloadFlag)
	}

	rulesReload, err := resolve(rulesDir, rulesReload, "--managed-prometheus-rules-dir", "--managed-prometheus-reload", "http://127.0.0.1:9090/-/reload")
	if err != nil {
		return ManagedConfig{}, err
	}
	amReload, err = resolve(amFile, amReload, "--managed-alertmanager-file", "--managed-alertmanager-reload", "http://127.0.0.1:9093/-/reload")
	if err != nil {
		return ManagedConfig{}, err
	}
	return ManagedConfig{RulesDir: rulesDir, RulesReload: rulesReload, AMFile: amFile, AMReload: amReload}, nil
}

// paths lists the declared targets in the order shown in HostFacts.Managed.
func (c ManagedConfig) paths() []edgeproto.ManagedPath {
	var paths []edgeproto.ManagedPath
	if c.RulesDir != "" {
		paths = append(paths, edgeproto.ManagedPath{Target: edgeproto.ManagedPrometheusRules, Path: path.Join(c.RulesDir, edgeproto.ManagedRulesFile), Reload: c.RulesReload})
	}
	if c.AMFile != "" {
		paths = append(paths, edgeproto.ManagedPath{Target: edgeproto.ManagedAlertmanager, Path: c.AMFile, Reload: c.AMReload})
	}
	return paths
}

// managedWriter serializes managed.write through the reload and any recovery.
type managedWriter struct {
	cfg    ManagedConfig
	mu     sync.Mutex
	client *http.Client
	log    *slog.Logger
}

// replaced is what replaceManaged put aside, for restoreManaged.
type replaced struct {
	existed        bool
	unchanged      bool
	previousSHA256 string
}

var (
	errUnsafePath  = errors.New("unsafe managed path")
	errUnsupported = errors.New("unsupported_platform")
)

func (w *managedWriter) Write(ctx context.Context, raw json.RawMessage) (any, error) {
	var params edgeproto.ManagedWriteParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}

	var target, file, reloadURL, digest string
	var result edgeproto.ManagedWriteResult
	if w.log != nil {
		defer func() {
			w.log.Info("managed.write", "target", target, "path", file, "code", result.Code, "sha256", digest)
		}()
	}
	fail := func(code, message string) (any, error) {
		result.Code, result.Message = code, message
		return result, nil
	}

	switch params.Target {
	case edgeproto.ManagedPrometheusRules:
		if w.cfg.RulesDir != "" {
			file = path.Join(w.cfg.RulesDir, edgeproto.ManagedRulesFile)
			reloadURL = w.cfg.RulesReload
		}
	case edgeproto.ManagedAlertmanager:
		file, reloadURL = w.cfg.AMFile, w.cfg.AMReload
	default:
		return fail(edgeproto.ManagedInvalid, "未知的受管目标")
	}
	target = params.Target
	if file == "" {
		return fail(edgeproto.ManagedNotDeclared, "本机未声明此受管路径")
	}
	if len(params.Content) > edgeproto.ManagedMaxContent || !utf8.Valid(raw) || !utf8.ValidString(params.Content) {
		return fail(edgeproto.ManagedInvalid, "内容过大或不是有效的 UTF-8")
	}
	sum := sha256.Sum256([]byte(params.Content))
	calculated := hex.EncodeToString(sum[:])
	if params.SHA256 != calculated {
		return fail(edgeproto.ManagedInvalid, "SHA256 必须是与内容相符的 64 位小写十六进制")
	}
	digest = calculated

	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return fail(edgeproto.ManagedWriteFailed, err.Error())
	}
	r, err := replaceManaged(file, params.Content)
	if err != nil {
		switch {
		case errors.Is(err, errUnsafePath):
			return fail(edgeproto.ManagedUnsafePath, err.Error())
		case errors.Is(err, errUnsupported):
			return fail(edgeproto.ManagedUnsupportedOS, err.Error())
		default:
			return fail(edgeproto.ManagedWriteFailed, err.Error())
		}
	}
	if err := w.reload(ctx, reloadURL); err != nil {
		if restoreErr := restoreManaged(file, r); restoreErr != nil {
			return fail(edgeproto.ManagedRestoreFailed, fmt.Sprintf("%v；恢复文件失败：%v", err, restoreErr))
		}
		// Recovery must finish even if the tunnel dropped. The client still bounds the request.
		if reloadErr := w.reload(context.WithoutCancel(ctx), reloadURL); reloadErr != nil {
			return fail(edgeproto.ManagedRestoreFailed, fmt.Sprintf("%v；恢复后的重载失败：%v", err, reloadErr))
		}
		switch {
		case r.unchanged:
			return fail(edgeproto.ManagedReloadFailed, fmt.Sprintf("%v；原文件未改动，已重新重载", err))
		case r.existed:
			return fail(edgeproto.ManagedReloadFailed, fmt.Sprintf("%v；已恢复上一份并重新重载", err))
		default:
			return fail(edgeproto.ManagedReloadFailed, fmt.Sprintf("%v；已移除本次写入的文件并重新重载", err))
		}
	}

	result = edgeproto.ManagedWriteResult{OK: true, SHA256: digest, PreviousSHA256: r.previousSHA256}
	if r.unchanged {
		result.Code = edgeproto.ManagedAlreadyCurrent
	}
	return result, nil
}

func (w *managedWriter) reload(ctx context.Context, reloadURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reloadURL, nil)
	if err != nil {
		return fmt.Errorf("创建重载请求失败：%w", err)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("重载请求失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	detail := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(string(body), ""))
	message := fmt.Sprintf("重载返回 HTTP %d", resp.StatusCode)
	if detail = strings.TrimSpace(detail); detail != "" {
		message += "：" + detail
	}
	return errors.New(message)
}
