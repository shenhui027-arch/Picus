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

	"picus/internal/topology/catalog"
)

// ExporterRelation is one relation an exporter reports about the instance it watches, as the labels say.
type ExporterRelation struct {
	Rule     string // a relation rule name from the component catalog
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

// ExporterRelations reads the current relations and joins optional port samples by their full label set.
func (m *Module) ExporterRelations(ctx context.Context) ([]ExporterRelation, error) {
	prom, _, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()

	at := m.now()
	rules := catalog.Active().Relations()
	group, gctx := errgroup.WithContext(ctx)
	vectors := make([]model.Vector, len(rules))
	portVectors := make([]model.Vector, len(rules))
	for i, rule := range rules {
		group.Go(func() error {
			vector, _, err := m.instantVector(gctx, prom, rule.Query, at)
			vectors[i] = vector
			return err
		})
		if rule.PortQuery != "" {
			group.Go(func() error {
				vector, _, err := m.instantVector(gctx, prom, rule.PortQuery, at)
				portVectors[i] = vector
				return err
			})
		}
	}
	if err := group.Wait(); err != nil {
		return nil, m.upstream(prometheusSource, err)
	}

	var out []ExporterRelation
	for i, rule := range rules {
		ports := make(map[model.Fingerprint]int, len(portVectors[i]))
		for _, sample := range portVectors[i] {
			if value := float64(sample.Value); value >= 1 && value <= 65535 && value == math.Trunc(value) {
				ports[sample.Metric.Fingerprint()] = int(value)
			}
		}
		for _, sample := range vectors[i] {
			labels := sample.Metric
			host := strings.TrimSpace(string(labels[model.LabelName(rule.Host)]))
			var rawPort string
			if rule.Port != "" {
				rawPort = string(labels[model.LabelName(rule.Port)])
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
			if port == 0 && len(ports) > 0 {
				port = ports[labels.Fingerprint()]
			}
			var name string
			if rule.Group != "" {
				name = string(labels[model.LabelName(rule.Group)])
			}
			out = append(out, ExporterRelation{
				Rule: rule.Name, Job: string(labels["job"]), Instance: string(labels["instance"]),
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
