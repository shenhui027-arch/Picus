package skilltool

import (
	"regexp"
	"strings"
)

const (
	ElasticsearchInfoFilter = "name,cluster_name,cluster_uuid,version.number,version.distribution,version.build_flavor,tagline"
	elasticsearchIndex      = `^[A-Za-z0-9._*,-]{1,128}$`
	elasticsearchRepo       = `^[A-Za-z0-9._-]{1,64}$`
	elasticsearchPools      = `^(?:write|search|get|management|snapshot|force_merge|refresh|flush|generic|analyze)(?:,(?:write|search|get|management|snapshot|force_merge|refresh|flush|generic|analyze)){0,9}$`
)

func elasticsearchHTTP() *HTTPSpec {
	return &HTTPSpec{
		Auth: HTTPAuthCredentials, ProbePath: "/", VersionPath: "/", VersionField: "version.number",
		checkPath: elasticsearchPath,
		Routes: []HTTPRoute{
			{Path: "/", Query: map[string]string{"filter_path": regexp.QuoteMeta(ElasticsearchInfoFilter)}},
			elasticsearchProjection("/_cluster/health", nil, "cluster_name,status,number_of_nodes,number_of_data_nodes,active_primary_shards,active_shards,relocating_shards,initializing_shards,unassigned_shards,delayed_unassigned_shards,number_of_pending_tasks,number_of_in_flight_fetch,task_max_waiting_in_queue_millis,active_shards_percent_as_number", nil),
			elasticsearchCAT("/_cat/indices", nil, `(?:health,status,index,pri,rep,docs\.count,docs\.deleted,store\.size,pri\.store\.size|health,status,index,pri,rep,docs\.count,store\.size)`, "store.size:desc", map[string]string{"health": "red|yellow"}),
			elasticsearchCAT("/_cat/indices/{index}", map[string]string{"index": elasticsearchIndex}, `(?:health,status,index,pri,rep,docs\.count,docs\.deleted,store\.size,pri\.store\.size|health,status,index,pri,rep,docs\.count,store\.size)`, "store.size:desc", map[string]string{"health": "red|yellow"}),
			elasticsearchCAT("/_cat/shards", nil, "index,shard,prirep,state,docs,store,node,unassigned\\.reason,unassigned\\.at,unassigned\\.details", "state", nil),
			elasticsearchCAT("/_cat/shards/{index}", map[string]string{"index": elasticsearchIndex}, "index,shard,prirep,state,docs,store,node,unassigned\\.reason,unassigned\\.at,unassigned\\.details", "state", nil),
			elasticsearchProjection("/_cluster/allocation/explain", nil, "index,shard,primary,current_state,unassigned_info,can_allocate,allocate_explanation,node_allocation_decisions,cluster_info", map[string]string{"include_disk_info": "true|false", "include_yes_decisions": "false"}),
			elasticsearchCAT("/_cat/nodes", nil, "name,ip,node\\.role,master,heap\\.percent,ram\\.percent,cpu,load_1m,load_5m,load_15m,disk\\.used_percent,uptime,version", "heap.percent:desc", nil),
			elasticsearchCAT("/_cat/allocation", nil, "node,shards,disk\\.indices,disk\\.used,disk\\.avail,disk\\.total,disk\\.percent", "disk.percent:desc", nil),
			elasticsearchCAT("/_cat/thread_pool/{pools}", map[string]string{"pools": elasticsearchPools}, "node_name,name,active,queue,rejected,completed", "rejected:desc", nil),
			elasticsearchProjection("/_cluster/pending_tasks", nil, "tasks", nil),
			elasticsearchCAT("/_cat/recovery", nil, "index,shard,time,type,stage,source_node,target_node,files_percent,bytes_percent", "time:desc", map[string]string{"active_only": "true"}),
			elasticsearchCAT("/_cat/recovery/{index}", map[string]string{"index": elasticsearchIndex}, "index,shard,time,type,stage,source_node,target_node,files_percent,bytes_percent", "time:desc", map[string]string{"active_only": "true"}),
			elasticsearchCAT("/_cat/segments/{index}", map[string]string{"index": elasticsearchIndex}, "index,shard,prirep,segment,size,docs\\.count,docs\\.deleted,committed,searchable", "size:desc", nil),
			elasticsearchCAT("/_cat/plugins", nil, "name,component,version", "component", nil),
			elasticsearchCAT("/_cat/templates", nil, "name,index_patterns,order,version", "order:desc", nil),
			elasticsearchCAT("/_cat/aliases", nil, "alias,index,is_write_index", "alias", nil),
			elasticsearchCAT("/_cat/master", nil, "id,host,ip,node", "id", nil),
			elasticsearchProjection("/_cluster/state/blocks,master_node,version", nil, "cluster_name,cluster_uuid,master_node,version,blocks", nil),
			elasticsearchProjection("/_cluster/stats", nil, "status,indices.count,indices.shards.total,indices.docs,indices.store,nodes.count,nodes.versions,nodes.jvm.mem,nodes.os.mem,nodes.fs,nodes.plugins.name", nil),
			elasticsearchProjection("/_cluster/settings", nil, "persistent,transient", map[string]string{"flat_settings": "true"}, "flat_settings"),
			elasticsearchProjection("/_nodes/stats/jvm,os,fs,process,thread_pool,breaker", nil, "nodes.*.name,nodes.*.jvm.mem,nodes.*.jvm.gc,nodes.*.os.cpu,nodes.*.os.mem,nodes.*.fs.total,nodes.*.process.open_file_descriptors,nodes.*.process.max_file_descriptors,nodes.*.thread_pool.*.rejected,nodes.*.thread_pool.*.queue,nodes.*.breakers.*.tripped", nil),
			elasticsearchProjection("/_nodes/stats/indices", nil, "nodes.*.name,nodes.*.indices.docs,nodes.*.indices.store,nodes.*.indices.indexing.index_total,nodes.*.indices.indexing.index_failed,nodes.*.indices.search.query_total,nodes.*.indices.search.query_time_in_millis,nodes.*.indices.segments.count,nodes.*.indices.segments.memory_in_bytes,nodes.*.indices.merges.current,nodes.*.indices.query_cache.evictions,nodes.*.indices.fielddata.evictions", nil),
			{Path: "/_nodes/hot_threads", Query: map[string]string{"threads": "[1-5]", "ignore_idle_threads": "true", "type": "cpu|wait|block"}, Required: []string{"threads", "ignore_idle_threads"}},
			elasticsearchProjection("/_nodes/jvm,os,process,plugins", nil, "nodes.*.name,nodes.*.version,nodes.*.roles,nodes.*.jvm.version,nodes.*.jvm.vm_name,nodes.*.jvm.mem,nodes.*.os.name,nodes.*.os.available_processors,nodes.*.os.allocated_processors,nodes.*.process.max_file_descriptors,nodes.*.process.mlockall,nodes.*.plugins.name,nodes.*.plugins.version", nil),
			elasticsearchProjection("/{index}/_ilm/explain", map[string]string{"index": elasticsearchIndex}, "indices.*.index,indices.*.policy,indices.*.phase,indices.*.action,indices.*.step,indices.*.failed_step,indices.*.step_info.type,indices.*.step_info.reason", map[string]string{"only_errors": "true", "only_managed": "true"}),
			elasticsearchProjection("/_ilm/status", nil, "operation_mode", nil),
			elasticsearchProjection("/_slm/status", nil, "operation_mode", nil),
			elasticsearchProjection("/_slm/policy", nil, "*.policy.schedule,*.policy.repository,*.last_success,*.last_failure,*.next_execution,*.stats", nil),
			elasticsearchProjection("/_plugins/_ism/explain/{index}", map[string]string{"index": elasticsearchIndex}, "total_managed_indices,*.policy_id,*.index,*.state,*.action,*.step,*.retry_info,*.info.message,*.enabled,*.rolled_over", nil),
			elasticsearchProjection("/_opendistro/_ism/explain/{index}", map[string]string{"index": elasticsearchIndex}, "total_managed_indices,*.policy_id,*.index,*.state,*.action,*.step,*.retry_info,*.info.message,*.enabled,*.rolled_over", nil),
			elasticsearchProjection("/_health_report", nil, "cluster_name,status,indicators.*.status,indicators.*.symptom", map[string]string{"verbose": "false"}, "verbose"),
			elasticsearchProjection("/_snapshot/_all", nil, "*.type,*.settings", nil),
			elasticsearchCAT("/_cat/snapshots/{repo}", map[string]string{"repo": elasticsearchRepo}, "id,status,start_time,end_time,duration,indices,successful_shards,failed_shards,total_shards", "end_epoch:desc", nil),
			elasticsearchProjection("/_snapshot/_status", nil, "snapshots.snapshot,snapshots.repository,snapshots.state,snapshots.shards_stats,snapshots.stats", nil),
			{Path: "/_tasks", Query: map[string]string{"detailed": "false", "group_by": "parents|nodes|none", "actions": `[A-Za-z*:\[\]/,._-]{1,128}`, "filter_path": regexp.QuoteMeta("nodes.*.name,nodes.*.tasks,tasks,node_failures,task_failures")}, Required: []string{"detailed", "group_by", "filter_path"}},
			elasticsearchProjection("/_nodes/stats/search_backpressure", nil, "nodes.*.name,nodes.*.search_backpressure", nil),
		},
	}
}

func elasticsearchProjection(path string, segments map[string]string, filter string, query map[string]string, required ...string) HTTPRoute {
	if query == nil {
		query = make(map[string]string, 1)
	}
	query["filter_path"] = regexp.QuoteMeta(filter)
	return HTTPRoute{Path: path, Segments: segments, Query: query, Required: append([]string{"filter_path"}, required...)}
}

func elasticsearchCAT(path string, segments map[string]string, columns, sort string, extra map[string]string) HTTPRoute {
	query := map[string]string{"format": "json", "h": columns, "bytes": "b", "s": regexp.QuoteMeta(sort)}
	required := []string{"format", "h", "bytes", "s"}
	for key, value := range extra {
		query[key] = value
		if key == "active_only" {
			required = append(required, key)
		}
	}
	return HTTPRoute{Path: path, Segments: segments, Query: query, Required: required}
}

var elasticsearchBusinessPaths = sqlWordSet(`
	_search _msearch _count _doc _source _mget _termvectors _mtermvectors _explain
	_analyze _bulk _update _delete _reindex _pit _scroll _async_search _sql _eql
	_knn_search _field_caps _update_by_query _delete_by_query _rank_eval _mapping _settings
`)

func elasticsearchPath(path string) bool {
	for _, segment := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == ',' }) {
		if elasticsearchBusinessPaths[strings.ToLower(segment)] {
			return false
		}
	}
	return true
}
