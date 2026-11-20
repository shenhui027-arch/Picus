package telemetry

import (
	"cmp"
	"context"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"
)

// ExporterRelation is one relation an exporter reports about the instance it watches, as the labels say.
type ExporterRelation struct {
	Rule     string // a name of exporterRules
	Job      string
	Instance string // the instance label of the series: the exporter's target
	PeerHost string // the other end: a host name or an IP
	PeerPort int    // 0 when the series does not say
	Name     string // a group the relation is in (sentinel master_name), "" when none
}

// ScrapeTarget is one active target of Prometheus.
type ScrapeTarget struct {
	Job, Instance, ScrapeURL, Health string
}

// exporterRule reads one kind of relation from the labels of one metric.
type exporterRule struct {
	name  string
	query string // an instant query returning one series per relation
	host  string // the label holding the peer host, or host:port when port is ""
	port  string // the label holding the peer port, "" when host carries it
	group string // the label naming the group, "" when none
}

var exporterRules = []exporterRule{
	{name: "mysql_replica", query: `max by (job, instance, master_host, channel_name) (mysql_slave_status_slave_io_running)`, host: "master_host"},
	{name: "redis_replica", query: `max by (job, instance, master_host, master_port) (redis_slave_info)`, host: "master_host", port: "master_port"},
	{name: "redis_sentinel", query: `max by (job, instance, master_name, master_address) (redis_sentinel_master_status)`, host: "master_address", group: "master_name"},
	{name: "kafka_broker", query: `max by (job, instance, address, id) (kafka_broker_info)`, host: "address"},
}

// ExporterRelations reads the current relations and joins MySQL ports by replication channel.
func (m *Module) ExporterRelations(ctx context.Context) ([]ExporterRelation, error) {
	prom, _, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()

	at := m.now()
	group, gctx := errgroup.WithContext(ctx)
	vectors := make([]model.Vector, len(exporterRules))
	for i, rule := range exporterRules {
		group.Go(func() error {
			vector, _, err := m.instantVector(gctx, prom, rule.query, at)
			vectors[i] = vector
			return err
		})
	}
	var mysqlPortVector model.Vector
	group.Go(func() error {
		vector, _, err := m.instantVector(gctx, prom, `max by (job, instance, master_host, channel_name) (mysql_slave_status_master_port)`, at)
		mysqlPortVector = vector
		return err
	})
	if err := group.Wait(); err != nil {
		return nil, m.upstream(prometheusSource, err)
	}

	mysqlKey := func(labels model.Metric) [4]string {
		return [4]string{string(labels["job"]), string(labels["instance"]), string(labels["master_host"]), string(labels["channel_name"])}
	}
	mysqlPorts := map[[4]string]int{}
	for _, sample := range mysqlPortVector {
		if value := float64(sample.Value); value >= 1 && value <= 65535 && value == math.Trunc(value) {
			mysqlPorts[mysqlKey(sample.Metric)] = int(value)
		}
	}

	var out []ExporterRelation
	for i, rule := range exporterRules {
		for _, sample := range vectors[i] {
			labels := sample.Metric
			host := strings.TrimSpace(string(labels[model.LabelName(rule.host)]))
			var rawPort string
			if rule.port != "" {
				rawPort = string(labels[model.LabelName(rule.port)])
			}
			if rawPort == "" {
				if h, port, err := net.SplitHostPort(host); err == nil {
					host, rawPort = h, port
				} else if _, err := netip.ParseAddr(host); err != nil {
					// Keep a complete unbracketed IPv6 address intact.
					if split := strings.LastIndexByte(host, ':'); split >= 0 {
						if _, err := netip.ParseAddr(host[:split]); err == nil {
							host, rawPort = host[:split], host[split+1:]
						}
					}
				}
			}
			if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
				host = host[1 : len(host)-1]
			}
			if host == "" {
				continue
			}
			port := 0
			if value, err := strconv.ParseUint(rawPort, 10, 16); err == nil {
				port = int(value)
			}
			if port == 0 && rule.name == "mysql_replica" {
				port = mysqlPorts[mysqlKey(labels)]
			}
			var name string
			if rule.group != "" {
				name = string(labels[model.LabelName(rule.group)])
			}
			out = append(out, ExporterRelation{
				Rule: rule.name, Job: string(labels["job"]), Instance: string(labels["instance"]),
				PeerHost: host, PeerPort: port, Name: name,
			})
		}
	}
	slices.SortStableFunc(out, func(a, b ExporterRelation) int {
		return cmp.Or(cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Job, b.Job), cmp.Compare(a.Instance, b.Instance),
			cmp.Compare(a.PeerHost, b.PeerHost), cmp.Compare(a.PeerPort, b.PeerPort), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

// ScrapeTargets reads Prometheus's active targets with their relabelled identities.
func (m *Module) ScrapeTargets(ctx context.Context) ([]ScrapeTarget, error) {
	prom, _, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	targets, err := prom.Targets(ctx)
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	out := make([]ScrapeTarget, 0, len(targets.Active))
	for _, target := range targets.Active {
		out = append(out, ScrapeTarget{
			Job: string(target.Labels["job"]), Instance: string(target.Labels["instance"]),
			ScrapeURL: target.ScrapeURL, Health: string(target.Health),
		})
	}
	return out, nil
}
