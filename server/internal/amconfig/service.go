package amconfig

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/alertmanager"
	"picus/internal/alertpolicy"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/secrets"
)

type Channels interface {
	AlertmanagerChannelRefs(ctx context.Context) ([]ChannelRef, error)
	ImportChannels(ctx context.Context, tx pgx.Tx, drafts []ChannelDraft, actor string) ([]int64, error)
	ImportedChannelConflicts(ctx context.Context, ids []int64) ([]ChannelConflict, error)
	RetireImportedChannels(ctx context.Context, tx pgx.Tx, ids []int64, actor, label string) ([]int64, error)
}

type ChannelConflict struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type Service struct {
	pool     *pgxpool.Pool
	store    *Store
	am       *alertmanager.Client
	channels Channels
	catalog  *catalogedit.Service
	cfg      config.Config
	log      *slog.Logger
	client   *http.Client

	importMu    sync.Mutex
	publishMu   sync.Mutex
	paused      int  // guarded by publishMu
	heldChange  bool // guarded by publishMu
	onChange    atomic.Pointer[func(string)]
	lastPublish atomic.Pointer[publishResult]

	startup        atomic.Pointer[startupCheck]
	retrying       bool // guarded by publishMu
	reconcileEvery time.Duration
	reconcileFor   time.Duration

	beforeCatalogBatch func(kind, dir string) error
}

// generatedHeader marks the file as Picus's own: a file without it was written by someone else.
const generatedHeader = "# 由 Picus 根据通知策略、抑制规则和静默时段生成，在这里修改会被覆盖。\n"

// stockConfig is what deploy/config/alertmanager.yml means: everything to the picus receiver. The
// bundled Alertmanager starts with it, and Picus takes it over without an import.
const stockConfig = `route:
  receiver: picus
  group_by: [alertname, service, instance]
  group_wait: 15s
  group_interval: 1m
  repeat_interval: 4h
receivers:
  - name: picus
    webhook_configs:
      - url: http://picus:8080/api/v1/incidents/alertmanager
        send_resolved: true
        http_config:
          authorization:
            type: Bearer
            credentials_file: /tmp/picus_webhook_token
`

type publishResult struct {
	At      string `json:"at"`
	OK      bool   `json:"ok"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func NewService(pool *pgxpool.Pool, box *secrets.Box, am *alertmanager.Client, channels Channels, catalog *catalogedit.Service, cfg config.Config, log *slog.Logger) *Service {
	return &Service{
		pool: pool, store: &Store{Pool: pool, Box: box}, am: am, channels: channels, catalog: catalog, cfg: cfg, log: log,
		client: &http.Client{CheckRedirect: httpapi.NoRedirect}, reconcileEvery: 5 * time.Second, reconcileFor: 3 * time.Minute,
	}
}

func (s *Service) mode() string {
	addresses := s.am.Addresses()
	if len(addresses) == 0 {
		return "none"
	}
	if s.cfg.AlertmanagerConfigDir != "" && s.cfg.AlertmanagerReloadURL != "" {
		reload, reloadErr := url.Parse(s.cfg.AlertmanagerReloadURL)
		source, sourceErr := url.Parse(addresses[0].URL)
		if reloadErr == nil && sourceErr == nil && reload.Host != "" && reload.Host == source.Host {
			return "bundled"
		}
	}
	return "external"
}

func (s *Service) generateInput(ctx context.Context, mode string, residual *string) (GenerateInput, error) {
	var in GenerateInput
	if mode == "bundled" {
		in.WebhookURL = "http://picus:8080" + alertmanager.PicusWebhookPath
		in.TokenFile = "/tmp/picus_webhook_token"
	} else {
		if s.cfg.Server.PublicURL == "" {
			return in, problem(http.StatusConflict, "public_url_missing", "请先设置 Picus 的公开访问地址")
		}
		in.WebhookURL = s.cfg.Server.PublicURL + alertmanager.PicusWebhookPath
	}
	in.Policies = alertpolicy.Active()
	in.Inhibits = alertpolicy.ActiveInhibits()
	if intervals := alertpolicy.ActiveIntervals(); intervals != nil {
		in.Intervals = intervals.Entries
	}
	if residual != nil {
		in.Residual = *residual
		return in, nil
	}
	value, _, err := s.store.Latest(ctx)
	if err != nil {
		return in, errors.New("无法读取已保存的 Alertmanager 透传配置")
	}
	in.Residual = value
	return in, nil
}

// codePrefix puts the codes in the console's alertpolicy namespace, where they are translated.
const codePrefix = "alertpolicy."

func problem(status int, code, message string) *catalog.PublishError {
	return &catalog.PublishError{Status: status, Code: codePrefix + code, Message: message}
}

func (s *Service) runningConfig(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.am.RunningConfig(ctx)
}

func (s *Service) Publish(ctx context.Context) error {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	return s.publish(ctx, nil)
}

// Hold defers publication while the catalogs are loaded and interrupted operations are recovered.
func (s *Service) Hold() (resume func()) {
	s.publishMu.Lock()
	s.paused++
	s.publishMu.Unlock()
	return sync.OnceFunc(func() {
		s.publishMu.Lock()
		defer s.publishMu.Unlock()
		s.paused--
		if s.paused > 0 {
			return
		}
		ctx := context.Background()
		result := s.reconcile(ctx, s.reconcileFor > 0)
		if result.Done || s.retrying {
			return
		}
		s.retrying = true
		retryCtx, cancel := context.WithTimeout(ctx, s.reconcileFor)
		go func() {
			defer cancel()
			s.retryStartup(retryCtx)
		}()
	})
}

// OnChange registers what runs after a committed change of the generated configuration.
func (s *Service) OnChange(fn func(actor string)) { s.onChange.Store(&fn) }

// Changed reports a committed change of one of the three alert directories. While an import or a
// rollback runs (paused), it is held and reported once, by the actor that ends it.
func (s *Service) Changed(actor string) {
	s.publishMu.Lock()
	if s.paused > 0 {
		s.heldChange = true
		s.publishMu.Unlock()
		return
	}
	s.publishMu.Unlock()
	if fn := s.onChange.Load(); fn != nil {
		(*fn)(actor)
	}
}

func (s *Service) changeDone(actor string) {
	s.publishMu.Lock()
	held := s.paused == 0 && s.heldChange
	if held {
		s.heldChange = false
	}
	s.publishMu.Unlock()
	if fn := s.onChange.Load(); held && fn != nil {
		(*fn)(actor)
	}
}

func (s *Service) configPath() string {
	return filepath.Join(s.cfg.AlertmanagerConfigDir, "alertmanager.yml")
}

func (s *Service) managed(ctx context.Context, previous []byte) (bool, error) {
	if previous == nil || strings.HasPrefix(string(previous), generatedHeader) {
		return true, nil
	}
	if stock, _, _ := Equivalent(string(previous), stockConfig); stock {
		return true, nil
	}
	var imported bool
	err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM alertmanager_residual WHERE status='applied')").Scan(&imported)
	return imported, err
}

// publish runs under publishMu. A confirmed import or rollback can pass its residual before committing.
func (s *Service) publish(ctx context.Context, residual *string) (err error) {
	if s.paused > 0 || s.mode() != "bundled" {
		return nil
	}
	defer func() {
		result := publishResult{At: time.Now().UTC().Format(time.RFC3339), OK: err == nil}
		var failure *catalog.PublishError
		if errors.As(err, &failure) {
			result.Code, result.Message = failure.Code, failure.Message
		}
		s.lastPublish.Store(&result)
	}()

	path := s.configPath()
	previous, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return problem(http.StatusBadGateway, "am_write_failed", "无法读取上一份 Alertmanager 配置文件")
	}
	if residual == nil {
		managed, err := s.managed(ctx, previous)
		if err != nil {
			return problem(http.StatusInternalServerError, "am_write_failed", "无法读取已保存的 Alertmanager 透传配置")
		}
		if !managed {
			return problem(http.StatusConflict, "am_unmanaged", "自带 Alertmanager 的 alertmanager.yml 有自定义内容：请先在「通知策略」里导入原文件，之后才由 Picus 接管")
		}
	}
	in, err := s.generateInput(ctx, "bundled", residual)
	if err != nil {
		s.log.Warn("读取生成 Alertmanager 配置所需的数据失败", "error", err)
		return problem(http.StatusUnprocessableEntity, "am_config_invalid", "生成 Alertmanager 配置失败")
	}
	generated, err := Generate(in)
	if err != nil {
		s.log.Warn("生成 Alertmanager 配置失败", "error", err)
		return problem(http.StatusUnprocessableEntity, "am_config_invalid", "生成 Alertmanager 配置失败")
	}
	content := generatedHeader + generated
	if existed && string(previous) == content {
		return nil
	}
	if err := writeAtomic(path, []byte(content)); err != nil {
		return problem(http.StatusBadGateway, "am_write_failed", "无法写入 Alertmanager 配置文件")
	}
	err = s.reload(ctx)
	if err == nil {
		running, readErr := s.runningConfig(ctx)
		switch {
		case readErr != nil:
			err = problem(http.StatusBadGateway, "am_not_loaded", "Alertmanager 已应答重载，但无法读取运行配置确认结果")
		default:
			equal, _, compareErr := Equivalent(content, running)
			if compareErr != nil || !equal {
				err = problem(http.StatusBadGateway, "am_not_loaded", "Alertmanager 运行的配置与刚下发的配置不一致或无法校验")
			}
		}
	}
	if err == nil {
		return nil
	}

	var restoreErr error
	if existed {
		restoreErr = writeAtomic(path, previous)
	} else if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
		restoreErr = err
	}
	if restoreErr != nil {
		s.log.Error("Alertmanager 配置下发后恢复文件失败", "error", restoreErr)
		return problem(http.StatusInternalServerError, "am_restore_failed", "恢复上一份 Alertmanager 配置失败，运行中的配置可能与已保存的配置不一致")
	}
	if reloadErr := s.reload(context.WithoutCancel(ctx)); reloadErr != nil {
		s.log.Warn("恢复上一份 Alertmanager 配置文件后重载失败", "error", reloadErr)
		return problem(http.StatusInternalServerError, "am_restore_reload_failed", "已恢复上一份配置文件，但 Alertmanager 重载失败，它运行的可能仍是刚下发的配置，请检查 Alertmanager")
	}
	return err
}

func (s *Service) reload(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.AlertmanagerReloadURL, nil)
	if err != nil {
		return problem(http.StatusBadGateway, "am_reload_unreachable", "无法向 Alertmanager 发送重载请求")
	}
	if addresses := s.am.Addresses(); len(addresses) != 0 && addresses[0].AuthHeader != "" {
		if source, err := url.Parse(addresses[0].URL); err == nil && source.Host == req.URL.Host {
			req.Header.Set("Authorization", addresses[0].AuthHeader)
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return problem(http.StatusBadGateway, "am_reload_unreachable", "无法连接 Alertmanager 重载接口")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return problem(http.StatusBadGateway, "am_reload_failed", fmt.Sprintf("Alertmanager 重载失败（HTTP %d）", resp.StatusCode))
	}
	return nil
}

func writeAtomic(path string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".alertmanager.yml.*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
