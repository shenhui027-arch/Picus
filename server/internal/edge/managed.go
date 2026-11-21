package edge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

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
	resolve := func(file, reload, pathFlag, reloadFlag, defaultReload string, isDir bool) (string, error) {
		if file == "" {
			if reload != "" {
				return "", fmt.Errorf("%s 需要同时指定 %s", reloadFlag, pathFlag)
			}
			return "", nil
		}
		if !path.IsAbs(file) || path.Clean(file) != file || strings.ContainsRune(file, 0) {
			return "", fmt.Errorf("%s 必须是规范的绝对路径，且不能含 NUL", pathFlag)
		}
		dir := file
		if !isDir {
			dir = path.Dir(file)
		}
		if systemDir(dir) {
			return "", fmt.Errorf("%s 不能用系统目录 %s，请用专用子目录，例如 /etc/prometheus/rules.d/picus", pathFlag, dir)
		}
		if reload == "" {
			return defaultReload, nil
		}
		u, err := url.Parse(reload)
		if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil &&
			u.RawQuery == "" && !u.ForceQuery && !strings.Contains(reload, "#") {
			host := u.Hostname()
			if host == "127.0.0.1" || host == "::1" {
				return reload, nil
			}
		}
		return "", fmt.Errorf("%s 必须是主机为 127.0.0.1 或 [::1] 的 HTTP(S) URL，且不能含用户信息、查询参数或片段", reloadFlag)
	}

	rulesReload, err := resolve(rulesDir, rulesReload, "--managed-prometheus-rules-dir", "--managed-prometheus-reload", "http://127.0.0.1:9090/-/reload", true)
	if err != nil {
		return ManagedConfig{}, err
	}
	amReload, err = resolve(amFile, amReload, "--managed-alertmanager-file", "--managed-alertmanager-reload", "http://127.0.0.1:9093/-/reload", false)
	if err != nil {
		return ManagedConfig{}, err
	}
	return ManagedConfig{RulesDir: rulesDir, RulesReload: rulesReload, AMFile: amFile, AMReload: amReload}, nil
}

// systemDir matches install.sh's managed_system_dir for clean, absolute directories.
func systemDir(dir string) bool {
	slashes := strings.Count(dir, "/")
	if slashes == 1 || (slashes == 2 && strings.HasPrefix(dir, "/home/")) {
		return true
	}
	for _, prefix := range []string{
		"/usr", "/boot", "/dev", "/proc", "/sys", "/run", "/tmp", "/var/tmp", "/root", "/etc/picus-edge", "/var/lib/picus-edge",
	} {
		if dir == prefix || strings.HasPrefix(dir, prefix+"/") {
			return true
		}
	}
	switch dir {
	case "/etc/systemd", "/etc/systemd/system", "/etc/default", "/etc/sysconfig", "/etc/security",
		"/etc/pam.d", "/etc/ssh", "/etc/sudoers.d", "/etc/cron.d", "/etc/profile.d", "/etc/init.d",
		"/etc/polkit-1", "/etc/ssl", "/etc/pki", "/var/lib", "/var/log", "/var/spool", "/var/cache",
		"/var/opt", "/var/local", "/var/mail", "/var/run", "/var/www":
		return true
	}
	return false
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
	dfd            int // -1 when closed or not opened
	base           string
	existed        bool
	unchanged      bool
	previousSHA256 string
	warnings       []string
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
	newMode := uint32(0o644)
	var check func([]byte, bool) error
	if target == edgeproto.ManagedAlertmanager {
		newMode = 0o640
		check = func(old []byte, oldOK bool) error {
			return checkAlertmanagerFiles(path.Dir(file), params.Content, old, oldOK)
		}
	}
	r, err := replaceManaged(file, params.Content, newMode, check)
	if err != nil {
		var refusal reasonError
		switch {
		case errors.As(err, &refusal):
			return fail(refusal.code, refusal.msg)
		case errors.Is(err, errUnsafePath):
			return fail(edgeproto.ManagedUnsafePath, err.Error())
		case errors.Is(err, errUnsupported):
			return fail(edgeproto.ManagedUnsupportedOS, err.Error())
		default:
			return fail(edgeproto.ManagedWriteFailed, err.Error())
		}
	}
	defer r.close()

	reloadCode := edgeproto.ManagedReloadFailed
	err = w.reload(ctx, reloadURL)
	if err == nil && target == edgeproto.ManagedAlertmanager {
		loaded, checkErr := w.alertmanagerLoaded(ctx, reloadURL, params.Content)
		if checkErr != nil {
			r.warnings = append(r.warnings, "未能核对 Alertmanager 是否加载了新文件："+checkErr.Error())
		} else if !loaded {
			reloadCode = edgeproto.ManagedNotLoaded
			err = errors.New("Alertmanager 重载后运行的不是刚写入的文件（单文件 bind 挂载的容器看不到替换后的文件，请改为挂载所在目录）")
		}
	}
	if err != nil {
		if restoreErr := restoreManaged(r); restoreErr != nil {
			return fail(edgeproto.ManagedRestoreFailed, fmt.Sprintf("%v；恢复文件失败：%v", err, restoreErr))
		}
		// Recovery must finish even if the tunnel dropped. The client still bounds the request.
		if reloadErr := w.reload(context.WithoutCancel(ctx), reloadURL); reloadErr != nil {
			return fail(edgeproto.ManagedRestoreFailed, fmt.Sprintf("%v；恢复后的重载失败：%v", err, reloadErr))
		}
		switch {
		case reloadCode == edgeproto.ManagedNotLoaded:
			return fail(reloadCode, err.Error())
		case r.unchanged:
			return fail(reloadCode, fmt.Sprintf("%v；原文件未改动，已重新重载", err))
		case r.existed:
			return fail(reloadCode, fmt.Sprintf("%v；已恢复上一份并重新重载", err))
		default:
			return fail(reloadCode, fmt.Sprintf("%v；已移除本次写入的文件并重新重载", err))
		}
	}

	result = edgeproto.ManagedWriteResult{
		OK: true, SHA256: digest, PreviousSHA256: r.previousSHA256, Message: strings.Join(r.warnings, "；"),
	}
	if r.unchanged {
		result.Code = edgeproto.ManagedAlreadyCurrent
	}
	return result, nil
}

func checkAlertmanagerFiles(dir, content string, old []byte, oldOK bool) error {
	refs, err := alertmanagerFileRefs(dir, strings.NewReader(content))
	if err != nil {
		return reasonError{code: edgeproto.ManagedInvalid, msg: "Alertmanager 配置不是有效的 YAML"}
	}
	previous := make(map[string]bool)
	if oldOK {
		oldRefs, err := alertmanagerFileRefs(dir, bytes.NewReader(old))
		if err == nil {
			for _, ref := range oldRefs {
				previous[ref] = true
			}
		}
	}
	for _, ref := range refs {
		if !strings.HasPrefix(ref, dir+"/") && !previous[ref] {
			return reasonError{code: edgeproto.ManagedOutsideFile, msg: fmt.Sprintf("配置引用了 Alertmanager 目录以外的文件 %s，原配置没有引用过，Edge 拒绝写入", ref)}
		}
	}
	return nil
}

func alertmanagerFileRefs(dir string, input io.Reader) ([]string, error) {
	var refs []string
	var walk func(*yaml.Node)
	walk = func(node *yaml.Node) {
		if node.Kind == yaml.MappingNode {
			for i := 0; i < len(node.Content); i += 2 {
				if !strings.HasSuffix(yamlScalarString(node.Content[i]), "_file") {
					continue
				}
				if ref := yamlScalarString(node.Content[i+1]); ref != "" {
					if !path.IsAbs(ref) {
						ref = path.Join(dir, ref)
					}
					refs = append(refs, path.Clean(ref))
				}
			}
		}
		// Anchor definitions are already in Content. Following aliases here could revisit them or cycle.
		for _, child := range node.Content {
			walk(child)
		}
	}
	decoder := yaml.NewDecoder(input)
	for {
		var node yaml.Node
		err := decoder.Decode(&node)
		if err == io.EOF {
			return refs, nil
		}
		if err != nil {
			return nil, err
		}
		walk(&node)
	}
}

func yamlScalarString(node *yaml.Node) string {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	var value string
	if node.Kind == yaml.ScalarNode {
		_ = node.Decode(&value)
	}
	return value
}

func (w *managedWriter) alertmanagerLoaded(ctx context.Context, reloadURL, content string) (bool, error) {
	base, ok := strings.CutSuffix(reloadURL, "/-/reload")
	if !ok {
		return false, errors.New("重载地址不以 /-/reload 结尾")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/metrics", nil)
	if err != nil {
		return false, errors.New("无法创建 /metrics 请求")
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("读取 /metrics 失败：%w", withoutURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return false, fmt.Errorf("/metrics 返回 HTTP %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 4<<20))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 || fields[0] != "alertmanager_config_hash" {
			continue
		}
		got, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			return false, errors.New("alertmanager_config_hash 不是有效数字")
		}
		// Alertmanager exports the first 48 bits of the raw file's MD5 as a little-endian number.
		sum := md5.Sum([]byte(content))
		want := float64(binary.LittleEndian.Uint64(sum[:8]) & ((1 << 48) - 1))
		return got == want, nil
	}
	if err := scanner.Err(); err != nil {
		return false, fmt.Errorf("读取 /metrics 失败：%w", err)
	}
	return false, errors.New("/metrics 缺少 alertmanager_config_hash")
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
