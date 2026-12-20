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
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	var err error
	if *reconcile {
		err = reconcileBeforeRollback(*path)
	} else {
		err = run(log, *path)
	}
	if err != nil {
		log.Error("picus stopped", "error", err)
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

func run(log *slog.Logger, path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	for _, key := range cfg.Retired {
		log.Warn("配置项已不再使用，已忽略", "key", key, "config", path)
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
	serving := false
	defer func() {
		if !serving {
			pool.Close()
		}
	}()
	if err := reconcileRestoredDB(ctx, pool); err != nil {
		return err
	}

	catalogModule := catalogedit.New(pool, cfg.Catalog.Dir, log)
	loadCatalog := func(d catalog.Domain) {
		rebuilt := 0
		if d.Key != nil {
			count, err := catalogModule.Heal(ctx, d.Dir)
			rebuilt = count
			if err != nil {
				log.Warn("catalog self-heal failed", "category", d.Dir, "error", err)
			}
			if _, err := catalogModule.Scan(ctx, d.Dir); err != nil {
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

	authService := auth.NewService(pool)
	if err := authService.Bootstrap(ctx, cfg.Security.InitialAdminPassword); err != nil {
		return err
	}
	if inUse, err := authService.InitialPasswordInUse(ctx); err != nil {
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
	queue := jobs.New(pool, log)
	incidentService := incidents.New(pool, authService, cfg, log)
	notifyService := notify.New(pool, authService, secretBox, queue, cfg, log)
	notifyService.Watch(incidentService)
	notifyService.CheckCredentials(ctx)
	telemetryModule := telemetry.New(cfg, log)
	telemetryModule.UseAudit(authService)
	sources := datasources.New(pool, secretBox, cfg, log)
	if err := sources.Load(ctx); err != nil {
		return err
	}
	amClient := alertmanager.New(sources, cfg.Alerting.Peers)
	amConfigModule := amconfig.NewService(pool, secretBox, amClient, notifyService, catalogModule, cfg, log)
	alertpolicy.UsePublisher(amConfigModule.Publish)
	resume := amConfigModule.Hold()
	for _, dir := range alertPolicyDirs {
		if d, ok := catalog.Lookup(dir); ok {
			loadCatalog(d)
		}
	}
	// An import a stopped process left half done is undone before anyone can edit.
	if err := amConfigModule.RecoverImports(ctx); err != nil {
		log.Warn("finish interrupted Alertmanager imports", "error", err)
	}
	resume()
	silencesModule := silences.New(pool, amClient, log)
	silencesModule.OnChange(incidentService.RequestSuppressionRefresh)
	alertPusher := alertpush.New(pool, amClient, incidentService, cfg.Alerting, cfg.Server.PublicURL, log)
	incidentService.UseAlertmanager(amClient.Configured, alertPusher.Kick)
	telemetryModule.UseSources(sources)
	incidentService.UseAlertRules(telemetryModule)
	telemetryModule.EnableCatalogTry()
	alertRulesModule := alertrules.New(pool, telemetryModule, incidentService, amClient, cfg, log)
	alertRulesModule.UseSources(sources)
	// Healing alert rules also publishes them, so start it after wiring the Prometheus source.
	if d, ok := catalog.Lookup(alertrules.Dir); ok {
		loadCatalog(d)
	}
	devicesModule := devices.New(pool, queue, authService, cfg.EdgeDir, cfg.Server.PublicURL, edgeImage(cfg), log, version)
	telemetryModule.UseDevices(devicesModule)
	sources.OnChange(telemetryModule.ProbeSoon)
	knowledgeModule := knowledge.New(pool, authService, cfg, log)
	knowledgeModule.UseVersion(version)
	knowledgeModule.StartRepoSync(ctx, secretBox)
	kubeModule := kube.New(pool, secretBox, devicesModule, log)
	topologyModule := topology.New(pool, authService, secretBox, devicesModule, telemetryModule, incidentService, cfg, log)
	telemetryModule.UseLiveness(topologyModule.ServiceLiveness)
	telemetryModule.UseServiceNodes(topologyModule.ServiceNodeIDs)
	devicesModule.OnRemove(topologyModule.ForgetDevice)
	devicesModule.OnMerge(topologyModule.MergeDevice)
	topologyModule.UseKube(kubeModule)
	incidentService.UseTopology(topologyModule)
	telemetryModule.SetSockets(topologyModule)
	instrumentModule := instrument.New(&cfg, devicesModule, topologyModule)
	actionsModule := actions.New(pool, queue, devicesModule, incidentService, log)
	actionsModule.AllowSelfApproval(cfg.Approval.AllowSelfApproval)
	// Catalog edits activate a tentative value before commit. Read only after all policy edits settle.
	managedAlertmanagerContent := func(ctx context.Context) ([]byte, error) {
		for _, dir := range alertPolicyDirs {
			unlock := catalog.Lock(dir)
			defer unlock()
		}
		return amConfigModule.ManagedContent(ctx)
	}
	managedModule := managed.New(pool, queue, secretBox, devicesModule, actionsModule.SelfApprovalAllowed, map[string]managed.Source{
		managed.KindAlertmanager:    managed.SourceFuncs{ReadyFunc: amConfigModule.ManagedReady, ContentFunc: managedAlertmanagerContent},
		managed.KindPrometheusRules: managed.SourceFuncs{ReadyFunc: alertRulesModule.ManagedReady, ContentFunc: alertRulesModule.ManagedContent},
	}, log)
	actionsModule.UseManagedDecisions(managedModule.DecideApproval)
	queueManagedChange := func(kind, actor string) {
		go func() {
			changeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := managedModule.Changed(changeCtx, kind, actor); err != nil {
				log.Warn("queue managed reconciliation", "kind", kind, "error", err)
			}
		}()
	}
	// UI edits and imports enqueue in their database transactions; file reloads notify here.
	amConfigModule.OnChange(func(actor string) { queueManagedChange(managed.KindAlertmanager, actor) })
	for _, dir := range alertPolicyDirs {
		catalog.OnActivate(dir, func(a catalog.Activation) {
			if a.Actor == "" {
				amConfigModule.Changed(a.Actor)
			}
		})
	}
	catalog.OnActivate(alertrules.Dir, func(a catalog.Activation) {
		if a.Actor == "" {
			queueManagedChange(managed.KindPrometheusRules, a.Actor)
		}
	})
	inspectionsModule := inspections.New(pool, queue, devicesModule, incidentService, log)
	pagesModule := pages.New(pool, log, cfg.Pages.RetentionDays, cfg.Pages.MaxVersions)
	inspectionsModule.SetPages(pagesModule)
	inspectionsModule.SetPageLanguage(cfg.Server.ReportLanguage)
	// The terminal is deliberately not in readAPI, the toolbox, MCP or workflows: only a person at the console opens one.
	changesModule := changes.New(pool, changes.Options{RetentionDays: cfg.Changes.RetentionDays})
	terminalModule := terminal.New(pool, queue, actionsModule, devicesModule, authService, terminal.Options{
		IdleTimeout: cfg.Terminal.IdleTimeout, RecordingMaxBytes: int64(cfg.Terminal.RecordingMaxMB) << 20,
		RecordingRetention: time.Duration(cfg.Terminal.RecordingRetentionDays) * 24 * time.Hour}, log, changesModule)

	// The agent reads through the modules' own GET routes, in process, so its tools share their
	// validation, limits and error messages. get_topology calls the topology module
	// directly, because it looks nodes up by name and shapes the graph for a model.
	siteZone, err := time.LoadLocation(cfg.Server.Timezone)
	if err != nil {
		return err
	}
	siteNow := func() time.Time { return time.Now().In(siteZone) }
	accountsModule := accounts.New(authService, log)
	accountsModule.SetStatsLocation(siteZone)
	actionsModule.SetStatsLocation(siteZone)
	inspectionsModule.SetStatsLocation(siteZone)
	pagesModule.SetLocation(siteZone)
	telemetryModule.SetLocation(siteZone)
	// Restart records, pulled from the Edges and the clusters; an abnormal restart opens an incident.
	restartsModule := restarts.New(pool, devicesModule, topologyModule, incidentService,
		restarts.Options{Config: cfg.Restarts, Location: siteZone, Interval: restarts.DefaultInterval}, log)
	restartsModule.UseKube(kubeModule)
	hostsecModule := hostsec.New(pool, queue, devicesModule, incidentService, topologyModule,
		hostsec.Options{Config: cfg.HostSecurity}, log)
	hostsecModule.SetStatsLocation(siteZone)
	readAPI := httpapi.ReadOnly(
		telemetryModule,
		devicesModule,
		incidentService,
		knowledgeModule,
		kubeModule,
		restartsModule,
		hostsecModule,
	)
	// A query that found nothing wrong reaches the model as one sentence; the detail stays with the step.
	builtinTools := agenttools.BuiltinWith(readAPI, topologyModule, siteNow, agenttools.Verdicts{
		Off: !cfg.Agent.Verdicts.Enabled, MetricDeviation: float64(cfg.Agent.Verdicts.MetricDeviationPercent) / 100,
		LogWarnLines: int64(cfg.Agent.Verdicts.LogWarnLines), TraceErrors: cfg.Agent.Verdicts.TraceErrors})
	skillToolNames := make([]string, 0, len(builtinTools))
	for _, tool := range builtinTools {
		skillToolNames = append(skillToolNames, tool.Name)
	}
	skillsModule := skills.New(pool, log, skills.Options{
		Dirs: skillDirs(cfg), Tools: skillToolNames, Hosts: devicesModule,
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
	mcpModule.UseApprovals(actionsModule)
	actionsModule.UseMCP(mcpModule)
	authService.OnUserDisabled(mcp.RevokeTokensOf)
	authService.OnUserDisabled(actions.WithdrawRequestsOf)
	authService.OnAdminRevoked(workflows.DisableEnabledBy)
	authService.OnUserDisabled(imbot.DisableBindingsOf)
	// What a run may use: the built-in tools, the skills, and the read-only tools of MCP servers.
	// propose_action is not here: each chat reply and each investigation builds its own (below), which
	// records where its requests come from and caps how many it files. It is for the platform's own
	// agent, not for outside MCP clients, so it is not in builtinTools either.
	toolbox := agent.Toolbox{agent.Static(builtinTools), skillsModule, mcpModule}
	llmService := llm.New(pool, authService, secretBox, log)
	for _, purpose := range []string{llm.PurposeChat, llm.PurposeInvestigation} {
		enabled, err := llmService.HasDefault(ctx, pool, purpose)
		if err != nil {
			log.Warn("could not check default model configuration", "purpose", purpose, "error", err)
			continue
		}
		log.Info("default model configuration (connectivity not tested)", "purpose", purpose, "enabled", enabled)
	}
	// Change records distilled into skill drafts; drafts share the terminal purge job.
	changeSkillModule := changeskill.New(pool, changesModule, llmService, skillsModule,
		changeskill.Options{DraftRetentionDays: cfg.Changes.DraftRetentionDays})
	changesModule.AlsoPurge(changeSkillModule.Purge)
	// Published change skills run step by step through the approvals center and the Edges' change actions.
	changeRunModule := changerun.New(pool, queue, devicesModule, actionsModule, log, changerun.Options{
		AuditRetentionDays: cfg.Changes.AuditRetentionDays, BackupRetentionDays: cfg.Changes.BackupRetentionDays})
	knowledgeModule.UseEmbeddings(llmService, queue, cfg.Knowledge.Embedding)
	knowledgeModule.DetectVector(ctx)
	llmService.SetEmbeddingHooks(knowledgeModule.VectorGuard, knowledgeModule.WakeIndexer)
	agentEngine := agent.New(pool, log)
	retention.Register(queue, pool, log, cfg.Retention, incidentService, changeRunModule, agentEngine)
	agentEngine.SetClock(siteNow) // the prompts tell the model the time in the zone of the site
	// Credentials in tool results, action output and page context are masked by the process default,
	// which catalog.Activate built from catalog.d/redaction/ above.
	agentEngine.SetToolConcurrency(cfg.Agent.ToolConcurrency)
	assistantTools := agent.Toolbox{agent.Static(builtinTools), agent.Static(workflows.BriefReadTools(pool, siteZone.String())), skillsModule, mcpModule}
	assistantModule := assistant.New(pool, llmService, agentEngine, assistantTools, log)
	assistantModule.UseMetrics(telemetryModule)
	assistantModule.UsePages(pagesModule)
	siteNotesModule := sitenotes.New(pool, log)
	assistantModule.SetSiteNotes(siteNotesModule.Section)
	authService.OnPasswordReset(terminalModule.VoidWindowsOf)
	authService.OnPasswordReset(assistantModule.StopRepliesOf)
	assistantModule.SetLanguage(cfg.Server.ReportLanguage)
	wireTrace(knowledgeModule, assistantModule)
	// The IM bot acts through the same exported paths as the console, as the Picus user each IM
	// identity is bound to. It is built before the queue starts, because notify sends through it.
	imbotModule := imbot.New(pool, secretBox, imbot.Deps{Users: authService, Incidents: incidentService, Approvals: actionsModule,
		Assistant: assistantModule, PublicURL: cfg.Server.PublicURL, AllowHTTP: cfg.Features.IMBotAllowHTTP}, log)
	imbotModule.SetLocation(siteZone)
	notifyService.UseBot(imbotModule)
	notifyService.UsePageReader(pagesModule.NotificationPage)
	pagesModule.UseSubscriptions(notifyService)
	investigateModule := investigate.New(pool, llmService, agentEngine, toolbox, readAPI, queue, log)
	investigateModule.SetLocation(siteZone) // incident times are written for the model in the zone of the site
	investigateModule.SetAlertRules(telemetryModule)
	investigateModule.SetTransportCheck(topologyModule.TCPSampleTargets, topologyModule.TCPSampleHistory, skillsModule.RunBuiltinScript)
	investigateModule.SetContainerTransportCheck(topologyModule.TCPContainerSnapshot)
	investigateModule.SetPages(pagesModule)
	investigateModule.SetPageVisualSources(topologyModule.ReportSubgraph, sources)
	pagesModule.RegisterMaintenance(ctx, queue, investigateModule.BackfillPages, inspectionsModule.BackfillPages)
	investigateModule.SetLanguage(cfg.Server.ReportLanguage)
	investigateModule.SetRetention(time.Duration(cfg.Investigation.ProcessRetentionDays) * 24 * time.Hour)
	investigateModule.SetModelRetries(cfg.Investigation.ModelRetries, cfg.Investigation.ModelRetryBackoff)
	investigateModule.SetChangeHistory(agenttools.RecentChanges(topologyModule, cfg.Fusion.Hops, agenttools.ChangeReaders{
		Runs: changeRunModule.InvestigationChanges, Records: changesModule.InvestigationChanges,
		Sessions: terminalModule.InvestigationChanges, Deliveries: managedModule.InvestigationChanges,
		Actions: actionsModule.InvestigationChanges,
	}), cfg.Investigation.ChangeLookback)
	investigateModule.SetReportRejections(cfg.Investigation.MaxReportRejections)
	investigateModule.SetTokenBudget(cfg.Investigation.TokenBudget)
	investigateModule.SetSiteNotes(siteNotesModule.Section)
	investigateModule.SetCaseStore(knowledgeModule)
	// People's word on replies and reports: corrections of reports become cases, of replies site note candidates.
	feedbackModule := feedback.New(pool, feedback.Deps{Conversations: assistantModule, Reports: investigateModule, Cases: knowledgeModule, Notes: siteNotesModule}, log)
	investigateModule.SetGrouping(cfg.Investigation.ConvergenceWait, cfg.Investigation.ConvergenceWaitP1)
	investigateModule.SetImpactObjects(cfg.Investigation.ImpactObjects)
	investigateModule.SetImpactSeverity(cfg.Investigation.ImpactSeverity)
	investigateModule.SetPersistAfter(cfg.Investigation.PersistAfter)
	investigateModule.Watch(incidentService)
	investigateModule.OnConcluded(notifyService.Conclusion)
	assistantModule.SetActionProposals(func(ctx context.Context, conversationID int64, user auth.User, ask string) []agent.Tool {
		origin := actions.Origin{Kind: actions.OriginConversation, ID: conversationID,
			OnBehalfOf: user.Username, OnBehalfOfID: user.ID}
		tools := conversationActionTools(actionsModule, origin)
		write, err := mcpModule.WriteTools(ctx, origin, ask)
		if err != nil {
			log.Warn("load mcp write tools", "conversation", conversationID, "error", err)
		} else {
			tools = append(tools, write...)
		}
		return tools
	})
	wireActionResults(actionsModule, assistantModule, log)
	investigateModule.SetActionProposals(func(reportID, incidentID int64, requestedBy string) []agent.Tool {
		origin := actions.Origin{Kind: actions.OriginInvestigation, ID: reportID, OnBehalfOf: requestedBy}
		return []agent.Tool{agenttools.ProposeAction(actionsModule, origin, agenttools.MaxActionProposals, incidentID), agenttools.ActionStatus(actionsModule, origin, incidentID)}
	})
	investigateModule.SetActionReader(actionsModule)
	workflowsModule := workflows.New(pool, queue, workflows.Deps{Tools: builtinTools, Skills: skillsModule, SiteNotes: siteNotesModule.Section, Models: llmService, Runner: agentEngine, Actions: actionsModule, Withdraw: actions.WithdrawByOrigin, WithdrawOne: actions.WithdrawOne, Notifier: notifyService, Incidents: incidentService, PublicURL: cfg.Server.PublicURL, ReportLanguage: cfg.Server.ReportLanguage, Pages: pagesModule, Timezone: siteZone.String()}, log)
	workflowsModule.SetStatsLocation(siteZone)
	defer func() {
		if serving {
			return
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		workflowsModule.Stop(stopCtx)
	}()
	postmortemModule := postmortem.New(pool, postmortem.Deps{Incidents: incidentService, Investigations: investigateModule, Actions: actionsModule, Workflows: workflowsModule,
		Topology: topologyModule, Knowledge: knowledgeModule, Models: llmService, Location: siteZone}, log)
	postmortemModule.SetPages(pagesModule, cfg.Server.ReportLanguage)
	// Whatever was running when the server last stopped is not running any more.
	if err := agentEngine.MarkInterrupted(ctx); err != nil {
		return err
	}
	if err := assistantModule.MarkInterrupted(ctx); err != nil {
		return err
	}
	if err := terminalModule.MarkInterrupted(ctx); err != nil {
		return err
	}

	// The shutdown path pauses dispatch without cancelling attempts in flight.
	if err := queue.Start(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	defer func() {
		if serving {
			return
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := queue.Stop(stopCtx); err != nil {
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
		VisibleReports: pagesModule.VisibleCount,
		Devices:        devicesModule, Kube: kubeModule, Topology: topologyModule, Telemetry: telemetryModule,
		Sources: sources, Incidents: incidentService, Investigations: investigateModule, Actions: actionsModule,
		Workflows: workflowsModule, Inspections: inspectionsModule, Terminal: terminalModule, Audit: authService,
		Assistant: assistantModule, Security: hostsecModule, SkillCount: skillsModule.Count, Pool: pool,
	}, log)
	// One module per line, so that modules added in parallel merge cleanly.
	modules := []httpapi.Module{
		telemetryModule,
		devicesModule,
		incidentService,
		silencesModule,
		amConfigModule,
		managedModule,
		notifyService,
		knowledgeModule,
		llmService,
		assistantModule,
		skillsModule,
		mcpModule,
		investigateModule,
		siteNotesModule,
		feedbackModule,
		topologyModule,
		instrumentModule,
		sources,
		accountsModule,
		actionsModule,
		inspectionsModule,
		pagesModule,
		workflowsModule,
		kubeModule,
		imbotModule,
		terminalModule,
		changesModule,
		changeSkillModule,
		changeRunModule,
		postmortemModule,
		homeModule,
		assets.New(topologyModule, incidentService, homeModule, log),
		alertRulesModule,
		catalogModule,
		restartsModule,
		hostsecModule,
	}
	// Every request and tunnel runs under serveCtx. It outlives the stop signal and is cancelled
	// after HTTP drains or reaches its own deadline.
	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()
	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           httpapi.New(authService, cfg, version, web.Console(), log, pool.Ping, modules...),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return serveCtx },
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	devicesModule.Listening()
	var bg sync.WaitGroup
	bgGo := func(fn func()) {
		bg.Add(1)
		go func() {
			defer bg.Done()
			fn()
		}()
	}
	bgGo(func() { telemetryModule.StartCapabilityProbe(ctx) })
	bgGo(func() { skillsModule.Watch(ctx, cfg.Skills.RescanInterval) })
	bgGo(func() {
		alertRulesModule.WatchShadowIsolation(ctx, time.Minute, func() {
			queueManagedChange(managed.KindPrometheusRules, "system")
		})
	})
	bgGo(func() {
		if err := incidentService.RefreshLegacyPrimaryReasons(ctx); err != nil && ctx.Err() == nil {
			log.Warn("refresh legacy fault group primary reasons", "error", err)
		}
	})
	startAlertSettlementWithWait(ctx, log, incidentService.SettleCycles, &bg)
	bgGo(func() { alertPusher.Run(ctx) })
	// A data source that stays unreachable opens an incident: investigations cannot read it meanwhile.
	bgGo(func() { sourcewatch.New(pool, sources, incidentService, log).Run(ctx) })
	bgGo(func() { incidentService.Reconcile(ctx, amClient.ActiveFingerprints) })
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
	serving = true
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return errors.Join(serveErr, shutdownServerWithWait(shutdownCtx, httpDrainTimeout, server, cancelServe, queue.Stop, modules, pool.Close, bg.Wait))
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
