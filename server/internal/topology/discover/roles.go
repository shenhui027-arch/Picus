package discover

import (
	"slices"
	"strings"
)

type componentRole struct {
	family, role string
	mainClasses  []string
	binaries     []string
	images       []string // image name or repository, optionally with a tag; trailing * is a wildcard
	ports        []int    // preferred port first
	requiredPort int      // distinguishes roles that share a binary
}

var componentFamilyLabels = map[string]string{
	"starrocks": "StarRocks", "doris": "Apache Doris", "dolphinscheduler": "DolphinScheduler",
	"clickhouse": "ClickHouse", "hdfs": "HDFS", "yarn": "YARN", "hbase": "HBase", "spark": "Spark",
	"flink": "Flink", "rocketmq": "RocketMQ", "pulsar": "Apache Pulsar", "mongodb": "MongoDB",
}

var componentRoleTable = []componentRole{
	{family: "starrocks", role: "FE", mainClasses: []string{"com.starrocks.starrocksfe"},
		images: []string{"starrocks/fe-*"}, ports: []int{8030, 9030, 9020, 9010}},
	{family: "starrocks", role: "BE", binaries: []string{"starrocks_be"},
		images: []string{"starrocks/be-*"}, ports: []int{8040, 9060, 9050, 8060}},
	{family: "starrocks", role: "CN", binaries: []string{"starrocks_be"}, requiredPort: 9070,
		images: []string{"starrocks/cn-*"}, ports: []int{8040, 9060, 9050, 8060, 9070}},
	{family: "doris", role: "FE", mainClasses: []string{"org.apache.doris.dorisfe"},
		images: []string{"apache/doris:fe-*"}, ports: []int{8030, 9030, 9020, 9010, 8070}},
	{family: "doris", role: "BE", binaries: []string{"doris_be"},
		images: []string{"apache/doris:be-*"}, ports: []int{8040, 9060, 9050, 8060}},
	{family: "doris", role: "Broker", mainClasses: []string{"org.apache.doris.broker.hdfs.brokerbootstrap"},
		images: []string{"apache/doris:broker-*"}, ports: []int{8000}},
	{family: "dolphinscheduler", role: "master", mainClasses: []string{"org.apache.dolphinscheduler.server.master.masterserver"},
		images: []string{"dolphinscheduler-master"}, ports: []int{5678, 5679}},
	{family: "dolphinscheduler", role: "worker", mainClasses: []string{"org.apache.dolphinscheduler.server.worker.workerserver"},
		images: []string{"dolphinscheduler-worker"}, ports: []int{1234, 1235}},
	{family: "dolphinscheduler", role: "api", mainClasses: []string{"org.apache.dolphinscheduler.api.apiapplicationserver"},
		images: []string{"dolphinscheduler-api"}, ports: []int{12345}},
	{family: "dolphinscheduler", role: "alert", mainClasses: []string{"org.apache.dolphinscheduler.alert.alertserver"},
		images: []string{"dolphinscheduler-alert-server"}, ports: []int{50052, 50053}},
	{family: "dolphinscheduler", role: "standalone", mainClasses: []string{
		"org.apache.dolphinscheduler.standaloneserver", "org.apache.dolphinscheduler.server.standaloneserver",
	}, images: []string{"dolphinscheduler-standalone-server"}, ports: []int{12345, 5678, 1234, 50052}},
	{family: "clickhouse", role: "server", binaries: []string{"clickhouse-server"},
		images: []string{"clickhouse-server"}, ports: []int{9000, 8123, 9009, 9004, 9005}},
	{family: "clickhouse", role: "keeper", binaries: []string{"clickhouse-keeper"},
		images: []string{"clickhouse-keeper"}, ports: []int{9181, 9234}},
	{family: "hdfs", role: "NameNode", mainClasses: []string{"org.apache.hadoop.hdfs.server.namenode.namenode"}, ports: []int{8020, 9870, 9871}},
	{family: "hdfs", role: "SecondaryNameNode", mainClasses: []string{"org.apache.hadoop.hdfs.server.namenode.secondarynamenode"}, ports: []int{9868}},
	{family: "hdfs", role: "DataNode", mainClasses: []string{"org.apache.hadoop.hdfs.server.datanode.datanode"}, ports: []int{9866, 9864, 9865, 9867}},
	{family: "hdfs", role: "JournalNode", mainClasses: []string{"org.apache.hadoop.hdfs.qjournal.server.journalnode"}, ports: []int{8485, 8480, 8481}},
	{family: "yarn", role: "ResourceManager", mainClasses: []string{"org.apache.hadoop.yarn.server.resourcemanager.resourcemanager"}, ports: []int{8032, 8088, 8030, 8031, 8033, 8090}},
	{family: "yarn", role: "NodeManager", mainClasses: []string{"org.apache.hadoop.yarn.server.nodemanager.nodemanager"}, ports: []int{8042, 8040, 8048}},
	{family: "hbase", role: "HMaster", mainClasses: []string{"org.apache.hadoop.hbase.master.hmaster"}, ports: []int{16000, 16010}},
	{family: "hbase", role: "RegionServer", mainClasses: []string{"org.apache.hadoop.hbase.regionserver.hregionserver"}, ports: []int{16020, 16030}},
	{family: "spark", role: "Master", mainClasses: []string{"org.apache.spark.deploy.master.master"}, ports: []int{7077, 8080, 6066}},
	{family: "spark", role: "Worker", mainClasses: []string{"org.apache.spark.deploy.worker.worker"}, ports: []int{8081}},
	{family: "spark", role: "HistoryServer", mainClasses: []string{"org.apache.spark.deploy.history.historyserver"}, ports: []int{18080}},
	{family: "flink", role: "JobManager", mainClasses: []string{
		"org.apache.flink.runtime.entrypoint.standalonesessionclusterentrypoint",
		"org.apache.flink.container.entrypoint.standaloneapplicationclusterentrypoint",
		"org.apache.flink.kubernetes.entrypoint.kubernetessessionclusterentrypoint",
		"org.apache.flink.kubernetes.entrypoint.kubernetesapplicationclusterentrypoint",
		"org.apache.flink.yarn.entrypoint.yarnsessionclusterentrypoint",
		"org.apache.flink.yarn.entrypoint.yarnapplicationclusterentrypoint",
	}, ports: []int{6123, 8081}},
	{family: "flink", role: "TaskManager", mainClasses: []string{
		"org.apache.flink.runtime.taskexecutor.taskmanagerrunner",
		"org.apache.flink.kubernetes.taskmanager.kubernetestaskexecutorrunner",
		"org.apache.flink.yarn.yarntaskexecutorrunner",
	}},
	{family: "flink", role: "HistoryServer", mainClasses: []string{"org.apache.flink.runtime.webmonitor.history.historyserver"}, ports: []int{8082}},
	{family: "rocketmq", role: "NameServer", mainClasses: []string{"org.apache.rocketmq.namesrv.namesrvstartup"}, ports: []int{9876}},
	{family: "rocketmq", role: "Broker", mainClasses: []string{"org.apache.rocketmq.broker.brokerstartup"}, ports: []int{10911, 10909, 10912}},
	{family: "rocketmq", role: "Controller", mainClasses: []string{"org.apache.rocketmq.controller.controllerstartup"}},
	{family: "rocketmq", role: "Proxy", mainClasses: []string{"org.apache.rocketmq.proxy.proxystartup"}},
	{family: "pulsar", role: "broker", mainClasses: []string{"org.apache.pulsar.pulsarbrokerstarter"}, ports: []int{6650, 8080}},
	{family: "pulsar", role: "bookie", mainClasses: []string{"org.apache.bookkeeper.server.main"}, ports: []int{3181}},
	{family: "pulsar", role: "proxy", mainClasses: []string{"org.apache.pulsar.proxy.server.proxyservicestarter"}, ports: []int{6650, 8080}},
	{family: "pulsar", role: "standalone", mainClasses: []string{"org.apache.pulsar.pulsarstandalonestarter"}, ports: []int{6650, 8080}},
	{family: "mongodb", role: "mongod", binaries: []string{"mongod"}, images: []string{"mongo"}, ports: []int{27017}},
	{family: "mongodb", role: "configsvr", binaries: []string{"mongod"}, requiredPort: 27019, ports: []int{27019}},
	{family: "mongodb", role: "shardsvr", binaries: []string{"mongod"}, requiredPort: 27018, ports: []int{27018}},
	{family: "mongodb", role: "mongos", binaries: []string{"mongos"}, ports: []int{27017}},
}

func (r componentRole) subtype() string {
	return r.family + "_" + strings.ToLower(r.role)
}

var componentRoles = func() map[string]componentRole {
	roles := make(map[string]componentRole, len(componentRoleTable))
	for _, role := range componentRoleTable {
		roles[role.subtype()] = role
	}
	return roles
}()

var componentProcessRoles = func() map[string][]componentRole {
	const commLimit = 15
	byProcess := map[string][]componentRole{}
	for _, role := range componentRoleTable {
		for _, class := range role.mainClasses {
			byProcess[class] = append(byProcess[class], role)
		}
		for _, binary := range role.binaries {
			byProcess[binary] = append(byProcess[binary], role)
			if len(binary) > commLimit {
				comm := binary[:commLimit]
				byProcess[comm] = append(byProcess[comm], role)
			}
		}
	}
	return byProcess
}()

func processComponentSubtype(process string, ports []int) string {
	base, override := "", ""
	for _, role := range componentProcessRoles[process] {
		if role.requiredPort == 0 {
			base = role.subtype()
		} else if slices.Contains(ports, role.requiredPort) {
			if override != "" {
				return role.family
			}
			override = role.subtype()
		}
	}
	if override != "" {
		return override
	}
	return base
}

func imageComponentSubtype(repository, name, tag string) string {
	if name == "" {
		return ""
	}
	for _, role := range componentRoleTable {
		for _, feature := range role.images {
			value := name
			if strings.Contains(feature, "/") {
				value = repository
			}
			if strings.Contains(feature, ":") {
				value += ":" + tag
			}
			if prefix, wild := strings.CutSuffix(feature, "*"); value == feature || (wild && strings.HasPrefix(value, prefix)) {
				return role.subtype()
			}
		}
	}
	return ""
}

// A single port used by several middleware families is too weak to infer a role.
var sharedRolePorts = func() map[int]bool {
	firstFamily := map[int]string{}
	shared := map[int]bool{}
	for subtype, ports := range defaultPorts {
		if _, isRole := componentRoles[subtype]; isRole {
			continue
		}
		for _, port := range ports {
			if first, exists := firstFamily[port]; !exists {
				firstFamily[port] = subtype
			} else if first != subtype {
				shared[port] = true
			}
		}
	}
	return shared
}()

func portComponentSubtype(family string, ports []int) string {
	best, highest := family, 0
	for _, role := range componentRoleTable {
		if role.family != family {
			continue
		}
		count, matched := 0, 0
		for _, port := range role.ports {
			if slices.Contains(ports, port) {
				count++
				matched = port
			}
		}
		switch {
		case count > highest:
			highest, best = count, role.subtype()
			if count == 1 && sharedRolePorts[matched] {
				best = family
			}
		case count == highest:
			best = family
		}
	}
	return best
}

func middlewareInstanceLabel(subtype string) string {
	if role, ok := componentRoles[subtype]; ok {
		return role.family + " " + role.role
	}
	return subtype
}
