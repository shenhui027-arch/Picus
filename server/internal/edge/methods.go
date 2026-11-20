package edge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"picus/internal/edge/snmp"
	"picus/internal/edgeproto"
)

// Upper bounds for one request, so a dead device or a huge block cannot hold a slot forever. The
// Edge deadlines expire before the server's, so a timed-out call releases its Edge slot first.
const (
	probeDeadline = 50 * time.Second
	walkDeadline  = 80 * time.Second
)

// DefaultMethods is the table of requests every Edge answers. Each method is read-only, and none
// takes a program name or command line from the server. The Agent separately registers action.run
// and inspect.run on an Executor carrying the machine owner's scope.
func DefaultMethods() map[string]Method {
	return map[string]Method{
		edgeproto.MethodPing: func(context.Context, json.RawMessage) (any, error) { return struct{}{}, nil },
		// topology.observe takes no params at all: what to look at is not the server's choice.
		edgeproto.MethodTopologyObserve: func(ctx context.Context, _ json.RawMessage) (any, error) {
			return collectTopology(ctx, ContainerConfig{}, nil), nil
		},
		edgeproto.MethodSNMPProbe:       snmpProbe,
		edgeproto.MethodSNMPWalk:        snmpWalk,
		edgeproto.MethodSNMPWalkProfile: snmpWalkProfile,
		// security.scan reads fixed places only: the server chooses which checks, nothing else.
		edgeproto.MethodSecurityScan: securityScan,
	}
}

func decodeParams(raw json.RawMessage, into any) error {
	if len(raw) == 0 {
		return errors.New("缺少请求参数")
	}
	if err := json.Unmarshal(raw, into); err != nil {
		// The decoder's message can quote input; say only that the shape is wrong.
		return errors.New("请求参数格式不对")
	}
	return nil
}

func snmpProbe(ctx context.Context, raw json.RawMessage) (any, error) {
	var p edgeproto.SNMPProbeParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, probeDeadline)
	defer cancel()
	res, err := snmp.Probe(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("SNMP 探测失败：%w", err)
	}
	return res, nil
}

func snmpWalk(ctx context.Context, raw json.RawMessage) (any, error) {
	var p edgeproto.SNMPWalkParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, walkDeadline)
	defer cancel()
	dev, err := snmp.Walk(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("SNMP 读取失败：%w", err)
	}
	return dev, nil
}

func snmpWalkProfile(ctx context.Context, raw json.RawMessage) (any, error) {
	var p edgeproto.SNMPWalkProfileParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, walkDeadline)
	defer cancel()
	dev, err := snmp.WalkProfile(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("SNMP 读取失败：%w", err)
	}
	return dev, nil
}
