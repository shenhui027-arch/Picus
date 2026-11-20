package telemetry

import (
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"

	"picus/internal/config"
)

// The observations map has an entry only for a present canonical metric.
type seriesObservation struct {
	labels []string
	err    error
}

type inventoryEntry struct {
	value   string
	aliases []string
}

type hostInventory struct {
	schema, label string
	entries       []inventoryEntry
}

type inventoryLookup struct {
	owner   *Dialect
	metrics []string
	vector  model.Vector
	values  []string
	err     error
}

type bindingTarget struct {
	kind, endpointLabel, nodeLabel string
	samples                        model.Vector
}

func (m *Module) probeDialectSeries(ctx context.Context, base config.Component, prom v1.API, now time.Time,
	dir *dialectCatalog, present map[string]bool, bind bool,
) (map[string]*seriesObservation, []hostInventory, []bindingTarget, []error) {
	observed := make(map[string]*seriesObservation)
	for _, metric := range dir.ordered {
		if present[metric.actual] {
			observed[metric.series.Name] = &seriesObservation{}
		}
	}
	var inventories []*inventoryLookup
	targets := make(map[string][]*bindingTarget)
	var targetOrder []*bindingTarget
	if bind {
		for _, kind := range objectKinds {
			for _, owner := range dir.byObject[kind] {
				if owner.Inventory != nil {
					var metrics []string
					for _, series := range owner.Series {
						if observed[series.Name] != nil {
							metrics = append(metrics, dir.metrics[series.Name].actual)
						}
					}
					if len(metrics) > 0 {
						inventories = append(inventories, &inventoryLookup{owner: owner, metrics: metrics})
					}
				}
				if target := owner.Targets; target != nil && observed[target.Metric] != nil {
					t := &bindingTarget{kind: kind, endpointLabel: target.GroupBy[0]}
					if len(target.OptionalGroupBy) > 0 {
						t.nodeLabel = target.OptionalGroupBy[0]
					}
					targets[target.Metric] = append(targets[target.Metric], t)
					targetOrder = append(targetOrder, t)
				}
			}
		}
	}
	start, end := now.Add(-15*time.Minute).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)
	fetchLabels := func(path string, metrics []string, failure string) ([]string, error) {
		params := url.Values{"match[]": metrics, "start": {start}, "end": {end}}
		var response struct {
			Status string   `json:"status"`
			Data   []string `json:"data"`
		}
		if err := m.getJSON(ctx, base, path, params, &response); err != nil {
			return nil, err
		}
		if response.Status != "success" {
			return nil, &badResponseError{errors.New(failure)}
		}
		return response.Data, nil
	}
	var probes errgroup.Group
	probes.SetLimit(4)
	fetchInventory := func(group *errgroup.Group, lookup *inventoryLookup, labels map[string]string) bool {
		inv := lookup.owner.Inventory
		if inv.LabelValues != "" {
			group.Go(func() error {
				lookup.values, lookup.err = fetchLabels("/api/v1/label/"+inv.LabelValues+"/values", lookup.metrics, "标签值查询未成功")
				return nil
			})
			return true
		}
		query, err := renderDialectQuery(lookup.owner, inv.Query, inventoryQuery, labels, "", "")
		if err == nil {
			query, err = rewriteMetricPrefixes(query, dir.prefixes)
		}
		if err != nil {
			if labels != nil {
				lookup.err = &badResponseError{err}
			}
			return false
		}
		group.Go(func() error {
			const hostLimit = 5000
			value, warnings, err := prom.Query(ctx, query, now, v1.WithLimit(hostLimit))
			if err != nil {
				lookup.err = err
				return nil
			}
			vector, ok := value.(model.Vector)
			if !ok || len(warnings) > 0 || len(vector) >= hostLimit {
				lookup.err = &badResponseError{errors.New("主机清单查询未返回完整的瞬时向量")}
			}
			lookup.vector = vector[:min(len(vector), hostLimit)]
			return nil
		})
		return true
	}
	var deferred []*inventoryLookup
	for _, lookup := range inventories {
		if !fetchInventory(&probes, lookup, nil) {
			deferred = append(deferred, lookup)
		}
	}
	for _, metric := range dir.ordered {
		observation := observed[metric.series.Name]
		if observation == nil {
			continue
		}
		probes.Go(func() error {
			labels, err := fetchLabels("/api/v1/labels", []string{metric.actual}, "标签查询未成功")
			observation.err = err
			if err == nil {
				observation.labels = slices.DeleteFunc(labels, func(label string) bool { return label == "__name__" })
				slices.Sort(observation.labels)
			}
			for _, target := range targets[metric.series.Name] {
				grouping := target.endpointLabel
				if target.nodeLabel != "" {
					if err != nil {
						continue
					}
					if slices.Contains(observation.labels, target.nodeLabel) {
						grouping += ", " + target.nodeLabel
					}
				}
				value, warnings, err := prom.Query(ctx, "count by ("+grouping+") ("+metric.actual+")", now)
				if vector, ok := value.(model.Vector); err == nil && ok && len(warnings) == 0 {
					target.samples = vector
				}
			}
			return nil
		})
	}
	_ = probes.Wait()

	seen := make(map[string]bool)
	if len(inventories) > 0 {
		host, _ := dir.deriveObjectCaps(ObjectHost, observed, false, nil)
		for _, series := range host.Series {
			for _, label := range series.Labels {
				seen[label] = true
			}
		}
	}
	// Inventories that reference a role need the result of the label probes first.
	var delayed errgroup.Group
	delayed.SetLimit(4)
	for _, lookup := range deferred {
		fetchInventory(&delayed, lookup, resolveDialectLabels(lookup.owner, observed, seen))
	}
	_ = delayed.Wait()

	var hosts []hostInventory
	var inventoryErrors []error
	for _, lookup := range inventories {
		inv := lookup.owner.Inventory
		host := hostInventory{schema: lookup.owner.Dialect, label: inv.LabelValues}
		if inv.Query != "" {
			host.label = resolveLabelRole(lookup.owner.Labels[inv.LabelRole], observed, seen)
			if o := observed[lookup.owner.Labels[inv.LabelRole].From]; o != nil && o.err != nil {
				lookup.vector = nil
				if lookup.err == nil {
					lookup.err = o.err
				}
			}
			for _, sample := range lookup.vector {
				entry := inventoryEntry{value: string(sample.Metric[model.LabelName(host.label)])}
				for _, label := range inv.Aliases {
					alias := string(sample.Metric[model.LabelName(label)])
					if value, _, err := net.SplitHostPort(alias); err == nil {
						alias = value
					}
					entry.aliases = append(entry.aliases, alias)
				}
				host.entries = append(host.entries, entry)
			}
		} else {
			for _, value := range lookup.values {
				host.entries = append(host.entries, inventoryEntry{value: value, aliases: []string{value}})
			}
		}
		hosts = append(hosts, host)
		if lookup.err != nil {
			inventoryErrors = append(inventoryErrors, lookup.err)
		}
	}
	bindings := make([]bindingTarget, 0, len(targetOrder))
	for _, target := range targetOrder {
		bindings = append(bindings, *target)
	}
	return observed, hosts, bindings, inventoryErrors
}

func resolveLabelRole(role LabelRole, observed map[string]*seriesObservation, seen map[string]bool) string {
	if role.From != "" {
		observation := observed[role.From]
		if observation == nil {
			return role.Default
		}
		if observation.err == nil {
			for _, label := range role.Candidates {
				if slices.Contains(observation.labels, label) {
					return label
				}
			}
		}
		return ""
	}
	for _, label := range role.Unless {
		if seen[label] {
			return ""
		}
	}
	for _, label := range role.Candidates {
		if seen[label] {
			return label
		}
	}
	return role.Default
}

func resolveDialectLabels(owner *Dialect, observed map[string]*seriesObservation, seen map[string]bool) map[string]string {
	labels := make(map[string]string)
	for key, role := range owner.Labels {
		if value := resolveLabelRole(role, observed, seen); value != "" {
			labels[key] = value
		}
	}
	return labels
}

func (d *dialectCatalog) deriveObjectCaps(kind string, observed map[string]*seriesObservation, probeFailed bool, inventoryErrors []error) (ObjectCaps, error) {
	obj := ObjectCaps{Object: kind, Status: "absent", Labels: map[string]string{}}
	if probeFailed {
		obj.Status = "failed"
	}
	owners := d.byObject[kind]
	inUse := make(map[*Dialect]bool)
	var schemas []string
	seen := make(map[string]bool)
	var reason error
	var borrowFailure *Reason
	for _, metric := range d.ordered {
		name, schema := metric.series.Name, metric.owner.Dialect
		observation := observed[name]
		own := metric.owner.Object == kind
		borrowed := false
		if observation != nil {
			if own {
				inUse[metric.owner] = true
			}
			for _, owner := range owners {
				for _, borrow := range owner.Borrow {
					if borrow.From != schema || !slices.Contains(borrow.Series, name) {
						continue
					}
					if observation.err != nil {
						if borrowFailure == nil {
							borrowFailure = &borrow.Unknown
						}
					} else if slices.Contains(observation.labels, borrow.RequireLabel) {
						inUse[owner] = true
						borrowed = true
					}
				}
			}
		}
		if !own && !borrowed {
			continue
		}
		series := SeriesCaps{Name: metric.actual, Schema: schema, Meaning: metric.series.Meaning, MeaningKey: name}
		if observation != nil {
			series.Present, series.Labels = true, observation.labels
			when := metric.owner.AvailableWhen
			if borrowed || when == nil || slices.Contains(when.Any, name) {
				obj.Status = "available"
			}
			if !slices.Contains(schemas, schema) {
				schemas = append(schemas, schema)
			}
			if reason == nil {
				reason = observation.err
			}
			for _, label := range series.Labels {
				seen[label] = true
			}
		}
		obj.Series = append(obj.Series, series)
	}
	obj.Schema = strings.Join(schemas, "+")
	var primary *Dialect
	for _, owner := range owners {
		if !inUse[owner] {
			continue
		}
		if primary == nil {
			primary = owner
		}
		for role, spec := range owner.Labels {
			if _, declared := primary.Labels[role]; owner != primary && (declared || obj.Labels[role] != "") {
				continue
			}
			if label := resolveLabelRole(spec, observed, seen); label != "" {
				obj.Labels[role] = label
			}
		}
	}
	if kind == ObjectHost && reason == nil && len(inventoryErrors) > 0 {
		reason = inventoryErrors[0]
	}
	if obj.Status == "absent" && borrowFailure != nil {
		obj.Status, obj.ReasonCode, obj.Reason = "failed", borrowFailure.Code, borrowFailure.Message
		reason = nil
	}
	return obj, reason
}
