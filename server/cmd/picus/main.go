// Command picus is the control-plane server: the API, background work and the embedded console.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/accounts"
	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/alertmanager"
	"picus/internal/alertpolicy"
	"picus/internal/alertpush"
	"picus/internal/alertrules"
	"picus/internal/amconfig"
	"picus/internal/assets"
	"picus/internal/assistant"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/changerun"
	"picus/internal/changes"
	"picus/internal/changeskill"
	"picus/internal/config"
	"picus/internal/datasources"
	"picus/internal/devices"
	"picus/internal/feedback"
	"picus/internal/home"
	"picus/internal/hostsec"
	"picus/internal/httpapi"
	"picus/internal/imbot"
	"picus/internal/incidents"
	"picus/internal/inspections"
	"picus/internal/instrument"
	"picus/internal/investigate"
	"picus/internal/jobs"
	"picus/internal/knowledge"
	"picus/internal/kube"
	"picus/internal/llm"
	"picus/internal/managed"
	"picus/internal/mcp"
	"picus/internal/notify"
	"picus/internal/pages"
	"picus/internal/postmortem"
	"picus/internal/redact"
	"picus/internal/restarts"
	"picus/internal/retention"
	"picus/internal/secrets"
	"picus/internal/silences"
	"picus/internal/sitenotes"
	"picus/internal/skills"
	"picus/internal/sourcewatch"
	"picus/internal/store"
	"picus/internal/telemetry"
	"picus/internal/terminal"
	"picus/internal/topology"
	"picus/internal/web"
	"picus/internal/workflows"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// Compose gives picus 40 seconds, leaving time after this shared shutdown deadline.
const shutdownTimeout = 25 * time.Second

// End streaming requests early enough for the modules to stop within the shared budget.
const httpDrainTimeout = 15 * time.Second

func main() {
	// The knowledge module parses uploads in a child process running this binary.
	if len(os.Args) > 1 && os.Args[1] == knowledge.ParseWorkerCommand {
		os.Exit(knowledge.RunParseWorker(os.Stdin, os.Stdout))
	}
	if len(os.Args) > 1 && os.Args[1] == "config" {
		os.Exit(configCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "catalog" {
		os.Exit(catalogCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "users" {
		os.Exit(usersCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "skills" {
		os.Exit(skillsCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "alertmanager" {
		os.Exit(alertmanagerCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "eval" {
		os.Exit(evalCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	flags := flag.NewFlagSet("picus", flag.ExitOnError)
	path := flags.String("config", config.DefaultPath, "配置文件 application.yaml 的路径")
	reconcile := flags.Bool("reconcile-restore", false, "只处理恢复标记，不迁移数据库或启动服务")
	_ = flags.Parse(os.Args[1:])
	var err error
	if *reconcile {
		err = reconcileBeforeRollback(*path)
	} else {
		err = run(*path)
	}
	if err != nil {
		jsonLogger(os.Stderr, slog.LevelInfo).Error("picus stopped", "error", err)
		os.Exit(1)
	}
}

// A rollback may start an older image, so reconcile its schema without applying new migrations.
func reconcileBeforeRollback(path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.Database.URL())
	if err != nil {
		return err
	}
	defer pool.Close()
	return reconcileRestoredDB(ctx, pool)
}

func reconcileRestoredDB(ctx context.Context, pool *pgxpool.Pool) error {
	// install.sh writes a marker that travels with the restored database and is never due for a worker.
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		marker, err := tx.Exec(ctx, `DELETE FROM public.jobs WHERE kind = 'database_restore_pending' AND run_at = 'infinity'`)
		if err != nil || marker.RowsAffected() == 0 {
			return err
		}
		actionCount, err := actions.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		runCount, err := changerun.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		deliveryCount, err := managed.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, "system", "database.restore_reconciled", "database",
			map[string]any{"action_requests": actionCount, "change_runs": runCount, "managed_deliveries": deliveryCount})
	})
	if err != nil {
		return fmt.Errorf("处理数据库恢复标记: %w", err)
	}
	return nil
}

func startAlertSettlement(ctx context.Context, log *slog.Logger, settle func(context.Context) error) {
	startAlertSettlementWithWait(ctx, log, settle, nil)
}

func startAlertSettlementWithWait(ctx context.Context, log *slog.Logger, settle func(context.Context) error, wg *sync.WaitGroup) {
	runSettlement := func(settleCtx context.Context) {
		if err := settle(settleCtx); err != nil && ctx.Err() == nil {
			log.Warn("settle alert cycles", "error", err)
		}
	}

	// Settle overdue cycles before starting the alert pusher and serving requests.
	startupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	runSettlement(startupCtx)
	cancel()

	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runSettlement(ctx)
			}
		}
	}()
}

// platform holds the services shared by the read-only API and the modules built on top of it.
type platform struct {
	cfg     config.Config
	log     *slog.Logger
	pool    *pgxpool.Pool
	serving bool
	siteNow func() time.Time

	catalog            *catalogedit.Service
	auth               *auth.Service
	queue              *jobs.Queue
	incidents          *incidents.Service
	notify             *notify.Service
	telemetry          *telemetry.Module
	sources            *datasources.Service
	amClient           *alertmanager.Client
	amConfig           *amconfig.Service
	silences           *silences.Module
	alertPusher        *alertpush.Module
	alertRules         *alertrules.Service
	devices            *devices.Module
	knowledge          *knowledge.Module
	kube               *kube.Module
	topology           *topology.Module
	instrument         *instrument.Module
	actions            *actions.Module
	managed            *managed.Module
	queueManagedChange func(kind, actor string)
	inspections        *inspections.Module
	pages              *pages.Service
	changes            *changes.Module
	terminal           *terminal.Module
	accounts           *accounts.Module
	restarts           *restarts.Module
	hostsec            *hostsec.Module
}

func run(path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	log, closeLog, err := platformLogger(cfg.Logging)
	if err != nil {
		return fmt.Errorf("初始化平台日志：%w", err)
	}
	defer closeLog()
	slog.SetDefault(log)
	for _, key := range cfg.Retired {
		log.Warn("配置项已不再使用，已忽略", "setting", key, "config", path)
	}
	// Built-in catalogs plus the site's catalog.d: one bad file stops the start, naming file and field.
	warnings, err := catalog.ActivateWithWarnings(cfg.Catalog.Dir)
	if err != nil {
		return fmt.Errorf("现场补充目录 %s 有误（可先用 picus catalog check 校验）：%w", cfg.Catalog.Dir, err)
	}
	for _, w := range warnings {
		log.Warn("site catalog", "warning", w.Error())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := store.Open(ctx, cfg.Database.URL())
	if err != nil {
		return err
	}
	p := &platform{cfg: cfg, log: log, pool: pool}
	defer func() {
		if !p.serving {
			pool.Close()
		}
	}()
	if err := reconcileRestoredDB(ctx, pool); err != nil {
		return err
	}

	p.catalog = catalogedit.New(pool, cfg.Catalog.Dir, log)
	loadCatalog := func(d catalog.Domain) {
		rebuilt := 0
		if d.Key != nil {
			count, err := p.catalog.Heal(ctx, d.Dir)
			rebuilt = count
			if err != nil {
				log.Warn("catalog self-heal failed", "category", d.Dir, "error", err)
			}
			if _, err := p.catalog.Scan(ctx, d.Dir); err != nil {
				log.Warn("catalog scan failed", "category", d.Dir, "error", err)
			}
		}
		if rebuilt > 0 {
			warnings, err := catalog.Reload(cfg.Catalog.Dir, d.Dir)
			for _, w := range warnings {
				log.Warn("site catalog", "category", d.Dir, "warning", w.Error())
			}
			if err != nil {
				log.Warn("catalog reload failed after self-heal", "category", d.Dir, "error", err)
			}
		} else if err := d.PublishActive(ctx); err != nil {
			log.Warn("catalog publish at startup failed", "category", d.Dir, "error", err)
		}
	}
	alertPolicyDirs := []string{"time-intervals", "inhibit-rules", "notification-policies"}
	for _, d := range catalog.Domains() {
		if d.Dir != alertrules.Dir && !slices.Contains(alertPolicyDirs, d.Dir) {
			loadCatalog(d)
		}
	}
	log.Info("redaction rules", "rules", redact.Default().Rules())

	p.auth = auth.NewService(pool)
	if err := p.auth.Bootstrap(ctx, cfg.Security.InitialAdminPassword); err != nil {
		return err
	}
	if inUse, err := p.auth.InitialPasswordInUse(ctx); err != nil {
		return err
	} else if inUse {
		log.Warn("an active account still uses the initial password; change it before exposing the console")
	}
	publicHTTPS := strings.HasPrefix(cfg.Server.PublicURL, "https://")
	if !publicHTTPS || !cfg.Server.CookieSecure {
		log.Warn("verify HTTPS at the reverse proxy and restrict direct HTTP access before production",
			"public_url_https", publicHTTPS, "cookie_secure", cfg.Server.CookieSecure)
	}

	secretBox, err := secrets.Load(cfg.Security.MasterKey, cfg.DataDir)
	if err != nil {
		return err
	}
	// Modules add their background workers to the queue before it starts, so everything that
	// queues work is built first.
	p.queue = jobs.New(pool, log)
	p.incidents = incidents.New(pool, p.auth, cfg, log)
	p.notify = notify.New(pool, p.auth, secretBox, p.queue, cfg, log)
	p.notify.Watch(p.incidents)
	p.notify.CheckCredentials(ctx)
	p.telemetry = telemetry.New(cfg, log)
	p.telemetry.UseAudit(p.auth)
	p.sources = datasources.New(pool, secretBox, cfg, log)
	if err := p.sources.Load(ctx); err != nil {
		return err
	}
	p.amClient = alertmanager.New(p.sources, cfg.Alerting.Peers)
	p.amConfig = amconfig.NewService(pool, secretBox, p.amClient, p.notify, p.catalog, cfg, log)
	alertpolicy.UsePublisher(p.amConfig.Publish)
	resume := p.amConfig.Hold()
	for _, dir := range alertPolicyDirs {
		if d, ok := catalog.Lookup(dir); ok {
			loadCatalog(d)
		}
	}
	// An import a stopped process left half done is undone before anyone can edit.
	if err := p.amConfig.RecoverImports(ctx); err != nil {
		log.Warn("finish interrupted Alertmanager imports", "error", err)
	}
	resume()
	p.silences = silences.New(pool, p.amClient, log)
	p.silences.OnChange(p.incidents.RequestSuppressionRefresh)
	p.alertPusher = alertpush.New(pool, p.amClient, p.incidents, cfg.Alerting, cfg.Server.PublicURL, log)
	p.incidents.UseAlertmanager(p.amClient.Configured, p.alertPusher.Kick)
	p.telemetry.UseSources(p.sources)
	p.incidents.UseAlertRules(p.telemetry)
	p.telemetry.EnableCatalogTry()
	p.alertRules = alertrules.New(pool, p.telemetry, p.incidents, p.amClient, cfg, log)
	p.alertRules.UseSources(p.sources)
	// Healing alert rules also publishes them, so start it after wiring the Prometheus source.
	if d, ok := catalog.Lookup(alertrules.Dir); ok {
		loadCatalog(d)
	}
	p.devices = devices.New(pool, p.queue, p.auth, cfg.EdgeDir, cfg.Server.PublicURL, edgeImage(cfg), log, version)
	p.telemetry.UseDevices(p.devices)
	p.sources.OnChange(p.telemetry.ProbeSoon)
	p.knowledge = knowledge.New(pool, p.auth, cfg, log)
	p.knowledge.UseVersion(version)
	p.knowledge.StartRepoSync(ctx, secretBox)
	p.kube = kube.New(pool, secretBox, p.devices, log)
	p.topology = topology.New(pool, p.auth, secretBox, p.devices, p.telemetry, p.incidents, cfg, log)
	p.telemetry.UseLiveness(p.topology.ServiceLiveness)
	p.telemetry.UseServiceNodes(p.topology.ServiceNodeIDs)
	p.devices.OnRemove(p.topology.ForgetDevice)
	p.devices.OnMerge(p.topology.MergeDevice)
	p.topology.UseKube(p.kube)
	p.incidents.UseTopology(p.topology)
	p.telemetry.SetSockets(p.topology)
	p.instrument = instrument.New(&p.cfg, p.devices, p.topology)
	p.actions = actions.New(pool, p.queue, p.devices, p.incidents, log)
	p.actions.AllowSelfApproval(cfg.Approval.AllowSelfApproval)
	// Catalog edits activate a tentative value before commit. Read only after all policy edits settle.
	managedAlertmanagerContent := func(ctx context.Context) ([]byte, error) {
		for _, dir := range alertPolicyDirs {
			unlock := catalog.Lock(dir)
			defer unlock()
		}
		return p.amConfig.ManagedContent(ctx)
	}
	p.managed = managed.New(pool, p.queue, secretBox, p.devices, p.actions.SelfApprovalAllowed, map[string]managed.Source{
		managed.KindAlertmanager:    managed.SourceFuncs{ReadyFunc: p.amConfig.ManagedReady, ContentFunc: managedAlertmanagerContent},
		managed.KindPrometheusRules: managed.SourceFuncs{ReadyFunc: p.alertRules.ManagedReady, ContentFunc: p.alertRules.ManagedContent},
	}, log)
	p.actions.UseManagedDecisions(p.managed.DecideApproval)
	p.queueManagedChange = func(kind, actor string) {
		go func() {
			changeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := p.managed.Changed(changeCtx, kind, actor); err != nil {
				log.Warn("queue managed reconciliation", "kind", kind, "error", err)
			}
		}()
	}
	// UI edits and imports enqueue in their database transactions; file reloads notify here.
	p.amConfig.OnChange(func(actor string) { p.queueManagedChange(managed.KindAlertmanager, actor) })
	for _, dir := range alertPolicyDirs {
		catalog.OnActivate(dir, func(a catalog.Activation) {
			if a.Actor == "" {
				p.amConfig.Changed(a.Actor)
			}
		})
	}
	catalog.OnActivate(alertrules.Dir, func(a catalog.Activation) {
		if a.Actor == "" {
			p.queueManagedChange(managed.KindPrometheusRules, a.Actor)
		}
	})
	p.inspections = inspections.New(pool, p.queue, p.devices, p.incidents, log)
	p.pages = pages.New(pool, log, cfg.Pages.RetentionDays, cfg.Pages.MaxVersions)
	p.inspections.SetPages(p.pages)
	p.inspections.SetPageLanguage(cfg.Server.ReportLanguage)
	// The terminal is deliberately not in readAPI, the toolbox, MCP or workflows: only a person at the console opens one.
	p.changes = changes.New(pool, changes.Options{RetentionDays: cfg.Changes.RetentionDays})
	p.terminal = terminal.New(pool, p.queue, p.actions, p.devices, p.auth, terminal.Options{
		IdleTimeout: cfg.Terminal.IdleTimeout, RecordingMaxBytes: int64(cfg.Terminal.RecordingMaxMB) << 20,
		RecordingRetention: time.Duration(cfg.Terminal.RecordingRetentionDays) * 24 * time.Hour}, log, p.changes)

	// The agent reads through the modules' own GET routes, in process, so its tools share their
	// validation, limits and error messages. get_topology calls the topology module
	// directly, because it looks nodes up by name and shapes the graph for a model.
	siteZone, err := time.LoadLocation(cfg.Server.Timezone)
	if err != nil {
		return err
	}
	p.siteNow = func() time.Time { return time.Now().In(siteZone) }
	p.accounts = accounts.New(p.auth, log)
	p.accounts.SetStatsLocation(siteZone)
	p.actions.SetStatsLocation(siteZone)
	p.inspections.SetStatsLocation(siteZone)
	p.pages.SetLocation(siteZone)
	p.telemetry.SetLocation(siteZone)
	// Restart records, pulled from the Edges and the clusters; an abnormal restart opens an incident.
	p.restarts = restarts.New(pool, p.devices, p.topology, p.incidents,
		restarts.Options{Config: cfg.Restarts, Location: siteZone, Interval: restarts.DefaultInterval}, log)
	p.restarts.UseKube(p.kube)
	p.hostsec = hostsec.New(pool, p.queue, p.devices, p.incidents, p.topology,
		hostsec.Options{Config: cfg.HostSecurity}, log)
	p.hostsec.SetStatsLocation(siteZone)
	readAPI := httpapi.ReadOnly(
		p.telemetry,
		p.devices,
		p.incidents,
		p.knowledge,
		p.kube,
		p.restarts,
		p.hostsec,
	)
	// A query that found nothing wrong reaches the model as one sentence; the detail stays with the step.
	builtinTools := agenttools.BuiltinWith(readAPI, p.topology, p.siteNow, agenttools.Verdicts{
		Off: !cfg.Agent.Verdicts.Enabled, MetricDeviation: float64(cfg.Agent.Verdicts.MetricDeviationPercent) / 100,
		LogWarnLines: int64(cfg.Agent.Verdicts.LogWarnLines), TraceErrors: cfg.Agent.Verdicts.TraceErrors})
	return p.start(ctx, stop, secretBox, siteZone, readAPI, builtinTools)
}

// start wires the agent and workflow modules before the job queue can dispatch work.
func (p *platform) start(ctx context.Context, stop context.CancelFunc, secretBox *secrets.Box, siteZone *time.Location,
	readAPI http.Handler, builtinTools []agent.Tool) error {
	cfg, log, pool := p.cfg, p.log, p.pool
	skillsModule := skills.New(pool, log, skills.Options{
		Dirs: skillDirs(cfg), Tools: agenttools.SkillToolNames(builtinTools), Hosts: p.devices,
		ToolsEnabled: cfg.Skills.Tools.Enabled, MaxToolCalls: cfg.Skills.Tools.MaxCallsPerRun,
		DisableDiagnostic: !cfg.Skills.Tools.Diagnostic,
	})
	if err := skillsModule.Reload(); err != nil {
		log.Warn("reload skills", "error", err)
	}
	mcpModule := mcp.New(pool, secretBox, builtinTools, mcp.Options{
		AllowStdio:  cfg.Features.MCPAllowStdio,
		PublicURL:   cfg.Server.PublicURL,
		Version:     version,
		SerialReads: !cfg.Agent.MCPConcurrentReads,
	}, log)
	mcpModule.SetStatsLocation(siteZone)
	mcpModule.UseApprovals(p.actions)
	p.actions.UseMCP(mcpModule)
	p.auth.OnUserDisabled(mcp.RevokeTokensOf)
	p.auth.OnUserDisabled(actions.WithdrawRequestsOf)
	p.auth.OnAdminRevoked(workflows.DisableEnabledBy)
	p.auth.OnUserDisabled(imbot.DisableBindingsOf)
	// What a run may use: the built-in tools, the skills, and the read-only tools of MCP servers.
	// propose_action is not here: each chat reply and each investigation builds its own (below), which
	// records where its requests come from and caps how many it files. It is for the platform's own
	// agent, not for outside MCP clients, so it is not in builtinTools either.
	toolbox := agent.Toolbox{agent.Static(builtinTools), skillsModule, mcpModule}
	llmService := llm.New(pool, p.auth, secretBox, log)
	for _, purpose := range []string{llm.PurposeChat, llm.PurposeInvestigation} {
		enabled, err := llmService.HasDefault(ctx, pool, purpose)
		if err != nil {
			log.Warn("could not check default model configuration", "purpose", purpose, "error", err)
			continue
		}
		log.Info("default model configuration (connectivity not tested)", "purpose", purpose, "enabled", enabled)
	}
	// Change records distilled into skill drafts; drafts share the terminal purge job.
	changeSkillModule := changeskill.New(pool, p.changes, llmService, skillsModule,
		changeskill.Options{DraftRetentionDays: cfg.Changes.DraftRetentionDays})
	p.changes.AlsoPurge(changeSkillModule.Purge)
	// Published change skills run step by step through the approvals center and the Edges' change actions.
	changeRunModule := changerun.New(pool, p.queue, p.devices, p.actions, log, changerun.Options{
		AuditRetentionDays: cfg.Changes.AuditRetentionDays, BackupRetentionDays: cfg.Changes.BackupRetentionDays})
	p.knowledge.UseEmbeddings(llmService, p.queue, cfg.Knowledge.Embedding)
	p.knowledge.DetectVector(ctx)
	llmService.SetEmbeddingHooks(p.knowledge.VectorGuard, p.knowledge.WakeIndexer)
	agentEngine := agent.New(pool, log)
	retention.Register(p.queue, pool, log, cfg.Retention, p.incidents, changeRunModule, agentEngine)
	agentEngine.SetClock(p.siteNow) // the prompts tell the model the time in the zone of the site
	// Credentials in tool results, action output and page context are masked by the process default,
	// which catalog.Activate built from catalog.d/redaction/ above.
	agentEngine.SetToolConcurrency(cfg.Agent.ToolConcurrency)
	assistantTools := agent.Toolbox{agent.Static(builtinTools), agent.Static(workflows.BriefReadTools(pool, siteZone.String())), skillsModule, mcpModule}
	assistantModule := assistant.New(pool, llmService, agentEngine, assistantTools, log)
	assistantModule.UseMetrics(p.telemetry)
	assistantModule.UsePageReads(httpapi.ReadOnly(p.telemetry, p.topology))
	assistantModule.UsePages(p.pages)
	siteNotesModule := sitenotes.New(pool, log)
	assistantModule.SetSiteNotes(siteNotesModule.Section)
	p.auth.OnPasswordReset(p.terminal.VoidWindowsOf)
	p.auth.OnPasswordReset(assistantModule.StopRepliesOf)
	assistantModule.SetLanguage(cfg.Server.ReportLanguage)
	wireTrace(p.knowledge, assistantModule)
	// The IM bot acts through the same exported paths as the console, as the Picus user each IM
	// identity is bound to. It is built before the queue starts, because notify sends through it.
	imbotModule := imbot.New(pool, secretBox, imbot.Deps{Users: p.auth, Incidents: p.incidents, Approvals: p.actions,
		Assistant: assistantModule, PublicURL: cfg.Server.PublicURL, AllowHTTP: cfg.Features.IMBotAllowHTTP}, log)
	imbotModule.SetLocation(siteZone)
	p.notify.UseBot(imbotModule)
	p.notify.UsePageReader(p.pages.NotificationPage)
	p.pages.UseSubscriptions(p.notify)
	investigateModule := investigate.New(pool, llmService, agentEngine, toolbox, readAPI, p.queue, log)
	investigateModule.SetLocation(siteZone) // incident times are written for the model in the zone of the site
	investigateModule.SetAlertRules(p.telemetry)
	investigateModule.SetTransportCheck(p.topology.TCPSampleTargets, p.topology.TCPSampleHistory, skillsModule.RunBuiltinScript)
	investigateModule.SetContainerTransportCheck(p.topology.TCPContainerSnapshot)
	investigateModule.SetPages(p.pages)
	investigateModule.SetPageVisualSources(p.topology.ReportSubgraph, p.sources)
	p.pages.RegisterMaintenance(ctx, p.queue, investigateModule.BackfillPages, p.inspections.BackfillPages)
	investigateModule.SetLanguage(cfg.Server.ReportLanguage)
	investigateModule.SetRetention(time.Duration(cfg.Investigation.ProcessRetentionDays) * 24 * time.Hour)
	investigateModule.SetModelRetries(cfg.Investigation.ModelRetries, cfg.Investigation.ModelRetryBackoff)
	investigateModule.SetChangeHistory(agenttools.RecentChanges(p.topology, cfg.Fusion.Hops, agenttools.ChangeReaders{
		Runs: changeRunModule.InvestigationChanges, Records: p.changes.InvestigationChanges,
		Sessions: p.terminal.InvestigationChanges, Deliveries: p.managed.InvestigationChanges,
		Actions: p.actions.InvestigationChanges,
	}), cfg.Investigation.ChangeLookback)
	investigateModule.SetReportRejections(cfg.Investigation.MaxReportRejections)
	investigateModule.SetTokenBudget(cfg.Investigation.TokenBudget)
	investigateModule.SetSiteNotes(siteNotesModule.Section)
	investigateModule.SetCaseStore(p.knowledge)
	// People's word on replies and reports: corrections of reports become cases, of replies site note candidates.
	feedbackModule := feedback.New(pool, feedback.Deps{Conversations: assistantModule, Reports: investigateModule, Cases: p.knowledge, Notes: siteNotesModule}, log)
	investigateModule.SetGrouping(cfg.Investigation.ConvergenceWait, cfg.Investigation.ConvergenceWaitP1)
	investigateModule.SetImpactObjects(cfg.Investigation.ImpactObjects)
	investigateModule.SetImpactSeverity(cfg.Investigation.ImpactSeverity)
	investigateModule.SetPersistAfter(cfg.Investigation.PersistAfter)
	investigateModule.Watch(p.incidents)
	investigateModule.OnConcluded(p.notify.Conclusion)
	assistantModule.SetActionProposals(func(ctx context.Context, conversationID int64, user auth.User, ask string) []agent.Tool {
		origin := actions.Origin{Kind: actions.OriginConversation, ID: conversationID,
			OnBehalfOf: user.Username, OnBehalfOfID: user.ID}
		tools := conversationActionTools(p.actions, origin)
		write, err := mcpModule.WriteTools(ctx, origin, ask)
		if err != nil {
			log.Warn("load mcp write tools", "conversation", conversationID, "error", err)
		} else {
			tools = append(tools, write...)
		}
		return tools
	})
	wireActionResults(p.actions, assistantModule, log)
	investigateModule.SetActionProposals(func(reportID, incidentID int64, requestedBy string) []agent.Tool {
		origin := actions.Origin{Kind: actions.OriginInvestigation, ID: reportID, OnBehalfOf: requestedBy}
		return []agent.Tool{agenttools.ProposeAction(p.actions, origin, agenttools.MaxActionProposals, incidentID), agenttools.ActionStatus(p.actions, origin, incidentID)}
	})
	investigateModule.SetActionReader(p.actions)
	workflowsModule := workflows.New(pool, p.queue, workflows.Deps{Tools: builtinTools, Skills: skillsModule, SiteNotes: siteNotesModule.Section, Models: llmService, Runner: agentEngine, Actions: p.actions, Withdraw: actions.WithdrawByOrigin, WithdrawOne: actions.WithdrawOne, Notifier: p.notify, Incidents: p.incidents, PublicURL: cfg.Server.PublicURL, ReportLanguage: cfg.Server.ReportLanguage, Pages: p.pages, Timezone: siteZone.String()}, log)
	workflowsModule.SetStatsLocation(siteZone)
	defer func() {
		if p.serving {
			return
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		workflowsModule.Stop(stopCtx)
	}()
	postmortemModule := postmortem.New(pool, postmortem.Deps{Incidents: p.incidents, Investigations: investigateModule, Actions: p.actions, Workflows: workflowsModule,
		Topology: p.topology, Knowledge: p.knowledge, Models: llmService, Location: siteZone}, log)
	postmortemModule.SetPages(p.pages, cfg.Server.ReportLanguage)
	// Whatever was running when the server last stopped is not running any more.
	if err := agentEngine.MarkInterrupted(ctx); err != nil {
		return err
	}
	if err := assistantModule.MarkInterrupted(ctx); err != nil {
		return err
	}
	if err := p.terminal.MarkInterrupted(ctx); err != nil {
		return err
	}

	// The shutdown path pauses dispatch without cancelling attempts in flight.
	if err := p.queue.Start(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	defer func() {
		if p.serving {
			return
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := p.queue.Stop(stopCtx); err != nil {
			log.Error("stop job queue", "error", err)
		}
	}()
	// After the queue has started: investigations still waiting are queued again.
	if err := investigateModule.MarkInterrupted(ctx); err != nil {
		return err
	}
	if err := workflowsModule.MarkInterrupted(ctx); err != nil {
		return err
	}

	if err := imbotModule.Start(ctx); err != nil {
		return err
	}

	homeModule := home.New(home.Deps{
		VisibleReports: p.pages.VisibleCount,
		Devices:        p.devices, Kube: p.kube, Topology: p.topology, Telemetry: p.telemetry,
		Sources: p.sources, Incidents: p.incidents, Investigations: investigateModule, Actions: p.actions,
		Workflows: workflowsModule, Inspections: p.inspections, Terminal: p.terminal, Audit: p.auth,
		Assistant: assistantModule, Security: p.hostsec, SkillCount: skillsModule.Count, Pool: pool,
	}, log)
	// One module per line, so that modules added in parallel merge cleanly.
	modules := []httpapi.Module{
		p.telemetry,
		p.devices,
		p.incidents,
		p.silences,
		p.amConfig,
		p.managed,
		p.notify,
		p.knowledge,
		llmService,
		assistantModule,
		skillsModule,
		mcpModule,
		investigateModule,
		siteNotesModule,
		feedbackModule,
		p.topology,
		p.instrument,
		p.sources,
		p.accounts,
		p.actions,
		p.inspections,
		p.pages,
		workflowsModule,
		p.kube,
		imbotModule,
		p.terminal,
		p.changes,
		changeSkillModule,
		changeRunModule,
		postmortemModule,
		homeModule,
		assets.New(p.topology, p.incidents, homeModule, log),
		p.alertRules,
		p.catalog,
		p.restarts,
		p.hostsec,
	}
	return p.serve(ctx, stop, skillsModule, modules)
}

func (p *platform) serve(ctx context.Context, stop context.CancelFunc, skillsModule *skills.Module, modules []httpapi.Module) error {
	cfg, log, pool := p.cfg, p.log, p.pool
	// Every request and tunnel runs under serveCtx. It outlives the stop signal and is cancelled
	// after HTTP drains or reaches its own deadline.
	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()
	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           httpapi.New(p.auth, cfg, version, web.Console(), log, pool.Ping, modules...),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return serveCtx },
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	p.devices.Listening()
	var bg sync.WaitGroup
	bgGo := func(fn func()) {
		bg.Add(1)
		go func() {
			defer bg.Done()
			fn()
		}()
	}
	bgGo(func() { p.telemetry.StartCapabilityProbe(ctx) })
	bgGo(func() { skillsModule.Watch(ctx, cfg.Skills.RescanInterval) })
	bgGo(func() {
		p.alertRules.WatchShadowIsolation(ctx, time.Minute, func() {
			p.queueManagedChange(managed.KindPrometheusRules, "system")
		})
	})
	bgGo(func() {
		if err := p.incidents.RefreshLegacyPrimaryReasons(ctx); err != nil && ctx.Err() == nil {
			log.Warn("refresh legacy fault group primary reasons", "error", err)
		}
	})
	startAlertSettlementWithWait(ctx, log, p.incidents.SettleCycles, &bg)
	bgGo(func() { p.alertPusher.Run(ctx) })
	// A data source that stays unreachable opens an incident: investigations cannot read it meanwhile.
	bgGo(func() { sourcewatch.New(pool, p.sources, p.incidents, log).Run(ctx) })
	bgGo(func() { p.incidents.Reconcile(ctx, p.amClient.ActiveFingerprints) })
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	log.Info("picus listening", "addr", cfg.Listen, "version", version, "site", cfg.Server.SiteName)

	var serveErr error
	select {
	case err := <-failed:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
	case <-ctx.Done():
	}
	stop()
	p.serving = true
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return errors.Join(serveErr, shutdownServerWithWait(shutdownCtx, httpDrainTimeout, server, cancelServe, p.queue.Stop, modules, pool.Close, bg.Wait))
}

func shutdownServer(ctx context.Context, drainTimeout time.Duration, server *http.Server, cancelServe context.CancelFunc,
	stopQueue func(context.Context) error, modules []httpapi.Module, closePool func()) error {
	return shutdownServerWithWait(ctx, drainTimeout, server, cancelServe, stopQueue, modules, closePool, nil)
}

func shutdownServerWithWait(ctx context.Context, drainTimeout time.Duration, server *http.Server, cancelServe context.CancelFunc,
	stopQueue func(context.Context) error, modules []httpapi.Module, closePool func(), waitBg func()) error {
	queueDone := make(chan struct{})
	var queueErr error
	go func() {
		queueErr = stopQueue(ctx)
		close(queueDone)
	}()
	drainCtx, cancelDrain := context.WithTimeout(ctx, drainTimeout)
	err := server.Shutdown(drainCtx)
	// Keep Edge tunnels available to active attempts until the drain deadline.
	select {
	case <-queueDone:
	case <-drainCtx.Done():
	}
	cancelDrain()
	cancelServe()
	// Shutdown does not track upgraded connections.
	_ = server.Close()
	var stoppers sync.WaitGroup
	for _, module := range modules {
		if stopper, ok := module.(httpapi.Stopper); ok {
			stoppers.Add(1)
			go func() {
				defer stoppers.Done()
				stopper.Stop(ctx)
			}()
		}
	}
	// Pool.Close waits for every checked-out connection. Start it once, but
	// never join a stuck close from the timeout path.
	done := make(chan struct{})
	closeDB := sync.OnceFunc(func() {
		go func() {
			closePool()
			close(done)
		}()
	})
	defer closeDB()
	go func() {
		stoppers.Wait()
		<-queueDone
		if waitBg != nil {
			waitBg()
		}
		closeDB()
	}()
	select {
	case <-done:
		return errors.Join(err, queueErr)
	case <-ctx.Done():
	}
	// Let stopQueue finish its CancelGrace outcome writeback and close the pool before returning.
	grace := time.NewTimer(jobs.CancelGrace + 2*time.Second)
	defer grace.Stop()
	select {
	case <-done:
		return errors.Join(err, queueErr)
	case <-grace.C:
		return errors.Join(err, ctx.Err())
	}
}

func skillDirs(cfg config.Config) []skills.Dir {
	skillPaths := cfg.Skills.Dirs()
	dirs := make([]skills.Dir, len(skillPaths))
	for i, dir := range skillPaths {
		source := skills.SourceUser
		if i == 0 {
			source = skills.SourceBuiltin
		}
		dirs[i] = skills.Dir{Path: dir, Source: source}
	}
	return dirs
}

// wireTrace joins version tracing and the assistant's questions: a trace goes on past a batch only on
// the person's stored answer, and the question about a trace cursor is worded by the knowledge
// module, not by the model.
func wireTrace(knowledgeModule *knowledge.Module, assistantModule *assistant.Module) {
	knowledgeModule.UseQuestions(assistantModule)
	assistantModule.UseCursorQuestions(func(ctx context.Context, user auth.User, cursor string) (*assistant.FixedQuestion, error) {
		text, options, params, ok, err := knowledgeModule.TraceQuestion(ctx, user, cursor)
		if !ok || err != nil {
			return nil, err
		}
		fixed := &assistant.FixedQuestion{Template: "trace", Text: text, Params: params}
		for _, option := range options {
			fixed.Options = append(fixed.Options, assistant.QuestionOption{ID: option[0], Label: option[1]})
		}
		return fixed, nil
	})
}

// conversationActionTools are the approval tools of one console reply: propose_action, and
// get_action_status for what became of what this conversation proposed.
func conversationActionTools(actionsModule *actions.Module, origin actions.Origin) []agent.Tool {
	return []agent.Tool{agenttools.ProposeAction(actionsModule, origin, agenttools.MaxActionProposals, 0), agenttools.ActionStatus(actionsModule, origin, 0)}
}

// wireActionResults sends what became of an action back to the conversation that proposed it, as a
// notice the model reads on the next turn; a report reads its actions live (investigate.SetActionReader).
// The notice leaves output and error text out of history; get_action_status reads them under the
// caller's current permissions. It is best effort: a notice lost to a crash or a failed write is not
// sent again; get_action_status and the approvals page tell.
func wireActionResults(actionsModule *actions.Module, assistantModule *assistant.Module, log *slog.Logger) {
	actionsModule.OnResult(func(ctx context.Context, req actions.Request) {
		if req.OriginKind != actions.OriginConversation || req.OriginID == nil {
			return
		}
		req = actions.WithoutOutput(req)
		note := actions.ResultNote(req)
		if req.Action == actions.ActionMCPCall {
			note = actions.NoticePrefix + mcp.ResultNote(req)
			if req.Status == actions.StatusUnknown {
				note += "\n\n" + actions.UnknownAdvice
			}
			note += "\n\n" + actions.OutputHint
		}
		// Output is masked like any tool result before it reaches the model.
		note, _ = redact.String(note)
		if err := assistantModule.PostNotice(ctx, *req.OriginID, note); err != nil {
			log.Warn("post action result to conversation", "request", req.ID, "conversation", *req.OriginID, "error", err)
		}
	})
}
