// Package anomaly is the anomaly detection rule pack (docs/设计/v0.1.2规划.md P1-4).
//
// Static thresholds either fire late or fire too often. The pack judges four kinds of metric —
// latency, error rate, saturation and backlog — against their own history instead:
//
//   - the baseline is quantile_over_time of the metric over a long window (a day by default), with
//     the most recent stretch left out so an ongoing episode does not lift its own baseline;
//   - a metric with a weekly rhythm is also compared with the same hour a week ago (offset 1w), and
//     both comparisons have to say abnormal;
//   - the value must also exceed an absolute floor, so a tiny baseline cannot turn small noise into
//     an alert, and a volume guard keeps very sparse series out;
//   - "for" decides how long the deviation must last; a deviation that has lasted new_normal_after
//     is taken as the new normal (a release that changed the level) and stops firing.
//
// Growth detects a positive slope over a long window. The rise from the smoothed window start must
// exceed both an absolute floor and a fraction of the starting level, and the current value must
// exceed a multiple of the same time yesterday. Growth disables new_normal_after. Each pending
// alert captures its object's historical baseline at entry. A firing alert persists that reference
// in Prometheus and uses the first available baseline if the snapshot is missing. It resolves when
// an observed value reaches the reference or falls below it, or when the signal is absent for max_gap.
// Set checkpoint_lookback to cover Prometheus' rules.alert.for-outage-tolerance plus one evaluation.
//
// Knowledge lives in the catalog, algorithms stay in code (catalog package):
//
//   - anomaly-profiles/: one entry per category (latency, error_rate, saturation, backlog, growth) holding
//     the shared parameters: baseline window and quantile, weekly comparison, for, ratio, absolute
//     floor, new-normal cut-off, the rca.DetectOnset parameters, and metric globs the category refuses;
//   - anomaly-rules/: one entry per signal, written per runtime form (service, host, container, pod,
//     process, component), never per site service: the PromQL of the value, the labels it is kept
//     by, an optional volume guard, and the few parameters a rule may override.
//
// The same resolved parameters feed both sides. Generate turns them into Prometheus recording and
// alerting rules delivered through the existing managed path (package alertrules: the bundled
// Prometheus rule file and reload, a Ruler's configuration API, or the file an Edge writes);
// OnsetOptions and RuleOnsetOptions turn them into rca.OnsetOptions for the investigation detector.
//
// Three layers (memory: 告警三层分工): detection belongs to Prometheus (these rules) and the Edge,
// routing and silences to Alertmanager, incidents to Picus. Prometheus sends the pack's alerts to
// Alertmanager itself; a detection Picus runs itself goes through incidents.NewIncident{Alert: true}
// with the labels of LocalAlertLabels, so Alertmanager routes and silences both alike.
//
// Naming (stable: incidents, skill routing and the console read them):
//
//   - group:            picus-anomaly (GroupName), evaluated every EvalInterval
//   - recording rules:  picus_anomaly:<rule>:<part>, part one of the Part* constants
//   - alert:            "Anomaly" + CamelCase(rule), e.g. service_entry_latency_p99 → AnomalyServiceEntryLatencyP99
//   - alert labels:     severity, picus_rule_pack=anomaly, picus_anomaly=<rule>,
//     picus_anomaly_category=<category>, picus_anomaly_method=baseline|weekly|growth,
//     component=<family> when the rule names a component family (skill routing by alias),
//     plus the rule's own "by" labels carried through from the series.
//
// Metrics the approach does not suit are refused by validation, not tuned around: 0/1 states,
// quantities with a physical limit (disk space keeps predict_linear in deploy/config/rules/host.yml),
// a new normal after a release (new_normal_after), and very sparse series (coverage and volume guards).
package anomaly
