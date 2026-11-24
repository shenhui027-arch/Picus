package skilltool

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	SQLServerVersionSQL = "SELECT TOP (1) CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(40)) AS product_version, CAST(SERVERPROPERTY('IsHadrEnabled') AS int) AS hadr, CAST(SERVERPROPERTY('EngineEdition') AS int) AS engine_edition"
	SQLServerAgentSQL   = "SELECT TOP (1) COUNT(*) FROM sys.dm_exec_sessions WHERE program_name LIKE N'SQLAgent%'"
	OracleVersionSQL    = "SELECT version_full, SYS_CONTEXT('USERENV','CON_NAME') FROM SYS.V_$INSTANCE FETCH FIRST 1 ROWS ONLY"
)

var sqlServerTemplates = [...]string{
	"SELECT TOP (1) CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(40)) AS product_version, CAST(SERVERPROPERTY('ProductLevel') AS nvarchar(40)) AS product_level, CAST(SERVERPROPERTY('ProductUpdateLevel') AS nvarchar(40)) AS update_level, CAST(SERVERPROPERTY('Edition') AS nvarchar(100)) AS edition, SERVERPROPERTY('EngineEdition') AS engine_edition, SERVERPROPERTY('IsClustered') AS is_clustered, SERVERPROPERTY('IsHadrEnabled') AS is_hadr_enabled, SERVERPROPERTY('IsSingleUser') AS is_single_user, CAST(SERVERPROPERTY('ErrorLogFileName') AS nvarchar(260)) AS error_log, i.sqlserver_start_time, i.cpu_count, i.max_workers_count FROM sys.dm_os_sys_info AS i",
	"SELECT TOP (30) LEFT(s.login_name,60) AS login_name, LEFT(s.host_name,60) AS host_name, LEFT(s.program_name,60) AS program_name, s.status, COUNT(*) AS session_count, SUM(CASE WHEN s.open_transaction_count > 0 THEN 1 ELSE 0 END) AS sessions_with_open_tran FROM sys.dm_exec_sessions AS s WHERE s.is_user_process = 1 GROUP BY s.login_name, s.host_name, s.program_name, s.status ORDER BY COUNT(*) DESC",
	"SELECT TOP (1) @@MAX_CONNECTIONS AS max_connections, (SELECT COUNT(*) FROM sys.dm_exec_connections) AS current_connections, (SELECT COUNT(*) FROM sys.dm_exec_sessions WHERE is_user_process = 1) AS user_sessions",
	"SELECT TOP (50) r.session_id, r.blocking_session_id, r.wait_type, r.wait_time AS wait_ms, LEFT(r.wait_resource,120) AS wait_resource, r.command, DB_NAME(r.database_id) AS db_name, LEFT(s.login_name,60) AS login_name, LEFT(s.host_name,60) AS host_name, LEFT(s.program_name,60) AS program_name FROM sys.dm_exec_requests AS r JOIN sys.dm_exec_sessions AS s ON s.session_id = r.session_id WHERE r.blocking_session_id <> 0 ORDER BY r.wait_time DESC",
	"SELECT TOP (20) s.session_id, LEFT(s.login_name,60) AS login_name, LEFT(s.host_name,60) AS host_name, LEFT(s.program_name,60) AS program_name, s.status, s.open_transaction_count, s.last_request_start_time, s.last_request_end_time FROM sys.dm_exec_sessions AS s WHERE s.session_id IN (SELECT blocking_session_id FROM sys.dm_exec_requests WHERE blocking_session_id > 0) AND s.session_id NOT IN (SELECT session_id FROM sys.dm_exec_requests WHERE blocking_session_id > 0)",
	"SELECT TOP (50) l.resource_type, DB_NAME(l.resource_database_id) AS db_name, l.request_mode, l.request_status, COUNT(*) AS lock_count FROM sys.dm_tran_locks AS l WHERE l.request_status IN (N'WAIT', N'CONVERT') GROUP BY l.resource_type, l.resource_database_id, l.request_mode, l.request_status ORDER BY COUNT(*) DESC",
	"SELECT TOP (50) w.session_id, w.wait_type, w.wait_duration_ms, w.blocking_session_id, LEFT(w.resource_description,120) AS resource_description FROM sys.dm_os_waiting_tasks AS w WHERE w.blocking_session_id IS NOT NULL AND w.wait_duration_ms > 0 ORDER BY w.wait_duration_ms DESC",
	"SELECT TOP (20) RTRIM(object_name) AS object_name, RTRIM(instance_name) AS lock_resource, cntr_value AS deadlocks_since_start FROM sys.dm_os_performance_counters WHERE RTRIM(counter_name) = N'Number of Deadlocks/sec' AND object_name LIKE N'%:Locks%' ORDER BY cntr_value DESC",
	"SELECT TOP (20) RTRIM(instance_name) AS lock_resource, RTRIM(counter_name) AS counter_name, cntr_value FROM sys.dm_os_performance_counters WHERE object_name LIKE N'%:Locks%' AND RTRIM(counter_name) IN (N'Lock Waits/sec', N'Lock Timeouts/sec', N'Lock Wait Time (ms)', N'Average Wait Time (ms)') AND RTRIM(instance_name) = N'_Total'",
	"SELECT TOP (20) wait_type, waiting_tasks_count, wait_time_ms, signal_wait_time_ms, wait_time_ms - signal_wait_time_ms AS resource_wait_ms, max_wait_time_ms FROM sys.dm_os_wait_stats WHERE waiting_tasks_count > 0 AND wait_type NOT IN (N'LAZYWRITER_SLEEP', N'KSOURCE_WAKEUP', N'ONDEMAND_TASK_QUEUE', N'DISPATCHER_QUEUE_SEMAPHORE', N'BROKER_TRANSMITTER', N'HADR_WORK_QUEUE', N'HADR_GROUP_COMMIT', N'LOGMGR_QUEUE', N'CHECKPOINT_QUEUE', N'SLEEP_TASK', N'SLEEP_SYSTEMTASK', N'XE_TIMER_EVENT', N'XE_DISPATCHER_WAIT', N'REQUEST_FOR_DEADLOCK_SEARCH', N'SQLTRACE_BUFFER_FLUSH', N'DIRTY_PAGE_POLL', N'WAITFOR', N'SP_SERVER_DIAGNOSTICS_SLEEP', N'FT_IFTS_SCHEDULER_IDLE_WAIT') ORDER BY wait_time_ms DESC",
	"SELECT TOP (1) m.total_physical_memory_kb / 1024 AS os_total_mb, m.available_physical_memory_kb / 1024 AS os_available_mb, m.system_memory_state_desc, p.physical_memory_in_use_kb / 1024 AS sql_in_use_mb, p.process_physical_memory_low, p.process_virtual_memory_low, p.page_fault_count FROM sys.dm_os_sys_memory AS m CROSS JOIN sys.dm_os_process_memory AS p",
	"SELECT TOP (40) RTRIM(object_name) AS object_name, RTRIM(counter_name) AS counter_name, cntr_value FROM sys.dm_os_performance_counters WHERE RTRIM(counter_name) IN (N'Page life expectancy', N'Memory Grants Pending', N'Total Server Memory (KB)', N'Target Server Memory (KB)')",
	"SELECT TOP (50) g.session_id, g.request_time, g.requested_memory_kb, g.required_memory_kb, g.wait_time_ms, g.dop, g.query_cost FROM sys.dm_exec_query_memory_grants AS g WHERE g.grant_time IS NULL ORDER BY g.wait_time_ms DESC",
	"SELECT TOP (1) SUM(unallocated_extent_page_count) * 8.0 / 1024 AS free_mb, SUM(version_store_reserved_page_count) * 8.0 / 1024 AS version_store_mb, SUM(internal_object_reserved_page_count) * 8.0 / 1024 AS internal_object_mb, SUM(user_object_reserved_page_count) * 8.0 / 1024 AS user_object_mb FROM tempdb.sys.dm_db_file_space_usage",
	"SELECT TOP (10) su.session_id, LEFT(es.login_name,60) AS login_name, LEFT(es.program_name,60) AS program_name, (su.user_objects_alloc_page_count - su.user_objects_dealloc_page_count) * 8 AS user_obj_kb, (su.internal_objects_alloc_page_count - su.internal_objects_dealloc_page_count) * 8 AS internal_obj_kb FROM sys.dm_db_session_space_usage AS su JOIN sys.dm_exec_sessions AS es ON es.session_id = su.session_id ORDER BY (su.user_objects_alloc_page_count - su.user_objects_dealloc_page_count + su.internal_objects_alloc_page_count - su.internal_objects_dealloc_page_count) DESC",
	"SELECT TOP (5) session_id, transaction_id, elapsed_time_seconds FROM sys.dm_tran_active_snapshot_database_transactions ORDER BY elapsed_time_seconds DESC",
	"SELECT TOP (50) name AS file_name, type_desc, size * 8.0 / 1024 AS size_mb, CASE WHEN max_size = -1 THEN NULL ELSE max_size * 8.0 / 1024 END AS max_size_mb, growth, is_percent_growth FROM tempdb.sys.database_files",
	"SELECT TOP (100) d.name, d.state_desc, d.recovery_model_desc, d.log_reuse_wait_desc FROM sys.databases AS d WHERE d.log_reuse_wait_desc <> N'NOTHING'",
	"SELECT TOP (200) RTRIM(instance_name) AS db_name, MAX(CASE WHEN RTRIM(counter_name) = N'Log File(s) Size (KB)' THEN cntr_value END) AS log_size_kb, MAX(CASE WHEN RTRIM(counter_name) = N'Log File(s) Used Size (KB)' THEN cntr_value END) AS log_used_kb, MAX(CASE WHEN RTRIM(counter_name) = N'Percent Log Used' THEN cntr_value END) AS percent_log_used FROM sys.dm_os_performance_counters WHERE object_name LIKE N'%:Databases%' AND RTRIM(counter_name) IN (N'Log File(s) Size (KB)', N'Log File(s) Used Size (KB)', N'Percent Log Used') GROUP BY RTRIM(instance_name)",
	"SELECT TOP (100) DB_NAME(database_id) AS db_name, name AS log_name, size * 8 / 1024 AS size_mb, CASE WHEN max_size IN (-1, 268435456) THEN NULL ELSE max_size * 8 / 1024 END AS max_size_mb, growth, is_percent_growth FROM sys.master_files WHERE type_desc = N'LOG' AND (growth = 0 OR max_size NOT IN (-1, 268435456))",
	"SELECT TOP (50) DB_NAME(vfs.database_id) AS db_name, mf.type_desc, vfs.num_of_reads, vfs.num_of_writes, CASE WHEN vfs.num_of_reads = 0 THEN 0 ELSE vfs.io_stall_read_ms * 1.0 / vfs.num_of_reads END AS avg_read_ms, CASE WHEN vfs.num_of_writes = 0 THEN 0 ELSE vfs.io_stall_write_ms * 1.0 / vfs.num_of_writes END AS avg_write_ms, vfs.io_stall_queued_read_ms, vfs.io_stall_queued_write_ms, vfs.sample_ms FROM sys.dm_io_virtual_file_stats(NULL, NULL) AS vfs JOIN sys.master_files AS mf ON mf.database_id = vfs.database_id AND mf.file_id = vfs.file_id ORDER BY (vfs.io_stall_read_ms + vfs.io_stall_write_ms) DESC",
	"SELECT TOP (200) d.name AS db_name, d.recovery_model_desc, d.state_desc, MAX(CASE WHEN b.type = 'D' THEN b.backup_finish_date END) AS last_full, MAX(CASE WHEN b.type = 'I' THEN b.backup_finish_date END) AS last_diff, MAX(CASE WHEN b.type = 'L' THEN b.backup_finish_date END) AS last_log, DATEDIFF(HOUR, MAX(CASE WHEN b.type = 'D' THEN b.backup_finish_date END), GETDATE()) AS hours_since_full FROM sys.databases AS d LEFT JOIN msdb.dbo.backupset AS b ON b.database_name = d.name COLLATE DATABASE_DEFAULT WHERE d.name <> N'tempdb' GROUP BY d.name, d.recovery_model_desc, d.state_desc ORDER BY MAX(CASE WHEN b.type = 'D' THEN b.backup_finish_date END)",
	"SELECT TOP (50) j.name AS job_name, h.step_id, h.step_name, h.run_status, DATETIMEFROMPARTS(h.run_date / 10000, h.run_date % 10000 / 100, h.run_date % 100, h.run_time / 10000, h.run_time % 10000 / 100, h.run_time % 100, 0) AS started_at, h.sql_severity, h.sql_message_id, LEFT(h.message, 200) AS message FROM msdb.dbo.sysjobhistory AS h JOIN msdb.dbo.sysjobs AS j ON j.job_id = h.job_id WHERE h.run_status = 0 AND h.run_date >= CONVERT(int, CONVERT(char(8), DATEADD(DAY, -7, GETDATE()), 112)) ORDER BY h.instance_id DESC",
	"SELECT TOP (100) name, enabled, date_modified FROM msdb.dbo.sysjobs WHERE enabled = 0",
	"SELECT TOP (100) j.name AS job_name, h.step_id, h.run_status, h.run_date, h.run_time, h.run_duration FROM msdb.dbo.sysjobhistory AS h JOIN msdb.dbo.sysjobs AS j ON j.job_id = h.job_id WHERE h.step_id = 0 ORDER BY h.instance_id DESC",
	"SELECT TOP (1) SERVERPROPERTY('IsHadrEnabled') AS is_hadr_enabled, SERVERPROPERTY('HadrManagerStatus') AS hadr_manager_status",
	"SELECT TOP (50) ar.replica_server_name, ar.availability_mode_desc, ar.failover_mode_desc, rs.role_desc, rs.operational_state_desc, rs.connected_state_desc, rs.recovery_health_desc, rs.synchronization_health_desc, rs.last_connect_error_number, LEFT(rs.last_connect_error_description,200) AS last_connect_error_description, rs.last_connect_error_timestamp FROM sys.availability_replicas AS ar LEFT JOIN sys.dm_hadr_availability_replica_states AS rs ON rs.replica_id = ar.replica_id AND rs.group_id = ar.group_id",
	"SELECT TOP (100) DB_NAME(drs.database_id) AS db_name, drs.is_local, drs.is_primary_replica, drs.synchronization_state_desc, drs.synchronization_health_desc, drs.database_state_desc, drs.is_suspended, drs.suspend_reason_desc, drs.log_send_queue_size AS log_send_queue_kb, drs.redo_queue_size AS redo_queue_kb, drs.redo_rate AS redo_rate_kb_s, drs.secondary_lag_seconds, drs.last_commit_time FROM sys.dm_hadr_database_replica_states AS drs",
	"SELECT TOP (100) DB_NAME(database_id) AS db_name, mirroring_state_desc, mirroring_role_desc, mirroring_safety_level_desc, mirroring_partner_name FROM sys.database_mirroring WHERE mirroring_guid IS NOT NULL",
	"SELECT TOP (200) name, state_desc, user_access_desc, is_read_only, is_in_standby, is_cleanly_shutdown, recovery_model_desc, page_verify_option_desc, is_auto_close_on, is_auto_shrink_on FROM sys.databases WHERE state <> 0 OR user_access <> 0 OR is_read_only = 1 OR is_cleanly_shutdown = 0 OR page_verify_option <> 2 OR is_auto_close_on = 1 OR is_auto_shrink_on = 1",
	"SELECT TOP (100) database_id, file_id, page_id, event_type, error_count, last_update_date FROM msdb.dbo.suspect_pages",
	"SELECT TOP (20) st.session_id, DATEDIFF(SECOND, at.transaction_begin_time, GETDATE()) AS tran_age_s, at.transaction_type, at.transaction_state, LEFT(es.login_name,60) AS login_name, LEFT(es.host_name,60) AS host_name, LEFT(es.program_name,60) AS program_name, es.status, es.last_request_end_time, es.open_transaction_count FROM sys.dm_tran_active_transactions AS at JOIN sys.dm_tran_session_transactions AS st ON st.transaction_id = at.transaction_id LEFT JOIN sys.dm_exec_sessions AS es ON es.session_id = st.session_id ORDER BY at.transaction_begin_time",
	"SELECT TOP (50) DB_NAME(dt.database_id) AS db_name, st.session_id, dt.database_transaction_begin_time, dt.database_transaction_log_record_count, dt.database_transaction_log_bytes_used FROM sys.dm_tran_database_transactions AS dt LEFT JOIN sys.dm_tran_session_transactions AS st ON st.transaction_id = dt.transaction_id WHERE dt.database_transaction_begin_time IS NOT NULL ORDER BY dt.database_transaction_begin_time",
	"SELECT TOP (20) qs.query_hash, SUM(qs.execution_count) AS exec_count, SUM(qs.total_worker_time) / NULLIF(SUM(qs.execution_count), 0) / 1000.0 AS avg_cpu_ms, SUM(qs.total_elapsed_time) / NULLIF(SUM(qs.execution_count), 0) / 1000.0 AS avg_elapsed_ms, SUM(qs.total_logical_reads) / NULLIF(SUM(qs.execution_count), 0) AS avg_logical_reads, MAX(qs.last_execution_time) AS last_exec, MIN(qs.creation_time) AS oldest_plan FROM sys.dm_exec_query_stats AS qs GROUP BY qs.query_hash ORDER BY SUM(qs.total_worker_time) DESC",
	"SELECT TOP (10) r.session_id, r.status, r.command, r.cpu_time AS cpu_ms, r.total_elapsed_time AS elapsed_ms, r.logical_reads, r.dop, DB_NAME(r.database_id) AS db_name, r.wait_type FROM sys.dm_exec_requests AS r JOIN sys.dm_exec_sessions AS s ON s.session_id = r.session_id WHERE s.is_user_process = 1 AND r.session_id <> @@SPID ORDER BY r.cpu_time DESC",
	"SELECT TOP (10) qs.query_hash, qs.execution_count, qs.total_worker_time / NULLIF(qs.execution_count, 0) / 1000.0 AS avg_cpu_ms, LEFT(SUBSTRING(st.text, (qs.statement_start_offset / 2) + 1, ((CASE qs.statement_end_offset WHEN -1 THEN DATALENGTH(st.text) ELSE qs.statement_end_offset END - qs.statement_start_offset) / 2) + 1), 200) AS statement_text FROM sys.dm_exec_query_stats AS qs CROSS APPLY sys.dm_exec_sql_text(qs.sql_handle) AS st ORDER BY qs.total_worker_time DESC",
	"SELECT TOP (20) r.session_id, r.blocking_session_id, LEFT(t.text, 200) AS statement_text FROM sys.dm_exec_requests AS r CROSS APPLY sys.dm_exec_sql_text(r.sql_handle) AS t WHERE r.blocking_session_id > 0 ORDER BY r.wait_time DESC",
	"SELECT TOP (30) DATEADD(ms, -1 * (si.ms_ticks - rb.[timestamp]), GETDATE()) AS event_time, rb.record.value('(./Record/SchedulerMonitorEvent/SystemHealth/ProcessUtilization)[1]', 'int') AS sql_cpu_pct, rb.record.value('(./Record/SchedulerMonitorEvent/SystemHealth/SystemIdle)[1]', 'int') AS idle_pct FROM (SELECT [timestamp], CONVERT(xml, record) AS record FROM sys.dm_os_ring_buffers WHERE ring_buffer_type = N'RING_BUFFER_SCHEDULER_MONITOR' AND record LIKE N'%<SystemHealth>%') AS rb CROSS JOIN sys.dm_os_sys_info AS si ORDER BY rb.[timestamp] DESC",
	"SELECT TOP (1) COUNT(*) AS visible_schedulers, SUM(current_tasks_count) AS current_tasks, SUM(runnable_tasks_count) AS runnable_tasks, SUM(work_queue_count) AS work_queue, SUM(current_workers_count) AS workers, SUM(pending_disk_io_count) AS pending_io FROM sys.dm_os_schedulers WHERE scheduler_id < 255 AND status = N'VISIBLE ONLINE'",
	"SELECT TOP (60) name, value, value_in_use FROM sys.configurations WHERE name IN (N'max server memory (MB)', N'min server memory (MB)', N'max degree of parallelism', N'cost threshold for parallelism', N'max worker threads', N'optimize for ad hoc workloads', N'user connections', N'remote admin connections', N'backup compression default')",
	"SELECT TOP (200) DB_NAME(database_id) AS db_name, type_desc, SUM(size) * 8 / 1024 AS size_mb, MIN(growth) AS min_growth FROM sys.master_files GROUP BY database_id, type_desc ORDER BY SUM(size) DESC",
	"SELECT TOP (50) v.volume_mount_point, v.total_mb, v.available_mb FROM (SELECT DISTINCT vs.volume_mount_point, vs.total_bytes / 1048576 AS total_mb, vs.available_bytes / 1048576 AS available_mb FROM sys.master_files AS f CROSS APPLY sys.dm_os_volume_stats(f.database_id, f.file_id) AS vs) AS v",
	SQLServerVersionSQL,
	SQLServerAgentSQL,
}

var oracleTemplates = [...]string{
	"SELECT i.instance_name, i.version, i.version_full, i.status, i.database_status, i.instance_role, TO_CHAR(i.startup_time,'YYYY-MM-DD\"T\"HH24:MI:SS') startup_time, i.logins, i.parallel, i.archiver, i.host_name, d.name db_name, d.cdb, d.open_mode, d.log_mode, d.database_role, SYS_CONTEXT('USERENV','CON_NAME') con_name FROM SYS.V_$INSTANCE i, SYS.V_$DATABASE d FETCH FIRST 1 ROWS ONLY",
	"SELECT con_id, name, open_mode, restricted, total_size FROM SYS.V_$PDBS ORDER BY con_id FETCH FIRST 50 ROWS ONLY",
	"SELECT resource_name, current_utilization, max_utilization, TRIM(limit_value) limit_value, CASE WHEN TRIM(limit_value)='UNLIMITED' OR NVL(TO_NUMBER(TRIM(limit_value)),0)=0 THEN NULL ELSE ROUND(100*current_utilization/TO_NUMBER(TRIM(limit_value)),1) END pct_of_limit FROM SYS.V_$RESOURCE_LIMIT WHERE resource_name IN ('processes','sessions','transactions','enqueue_locks','enqueue_resources','parallel_max_servers') FETCH FIRST 20 ROWS ONLY",
	"SELECT (SELECT COUNT(*) FROM SYS.V_$PROCESS) processes_used, (SELECT TO_NUMBER(value) FROM SYS.V_$PARAMETER WHERE name='processes') processes_limit, (SELECT COUNT(*) FROM SYS.V_$SESSION) sessions_used, (SELECT TO_NUMBER(value) FROM SYS.V_$PARAMETER WHERE name='sessions') sessions_limit FROM SYS.DUAL FETCH FIRST 1 ROWS ONLY",
	"SELECT username, status, COUNT(*) session_count, SUM(CASE WHEN taddr IS NOT NULL THEN 1 ELSE 0 END) with_open_txn, MAX(last_call_et) max_idle_or_active_s FROM SYS.V_$SESSION WHERE type='USER' GROUP BY username, status ORDER BY session_count DESC FETCH FIRST 30 ROWS ONLY",
	"SELECT username, SUBSTR(machine,1,200) machine, SUBSTR(program,1,200) program, COUNT(*) session_count FROM SYS.V_$SESSION WHERE type='USER' GROUP BY username, machine, program ORDER BY session_count DESC FETCH FIRST 30 ROWS ONLY",
	"SELECT sid, serial#, username, status, event, wait_class, ROUND(wait_time_micro/1e6,1) wait_s, sql_id, last_call_et, blocking_session_status, blocking_session FROM SYS.V_$SESSION WHERE type='USER' AND status='ACTIVE' AND wait_class<>'Idle' ORDER BY wait_time_micro DESC FETCH FIRST 30 ROWS ONLY",
	"SELECT w.sid waiter_sid, w.serial# waiter_serial, w.username waiter_user, w.event, ROUND(w.wait_time_micro/1e6,1) wait_s, w.blocking_instance, w.blocking_session blocker_sid, b.serial# blocker_serial, b.username blocker_user, b.status blocker_status, b.last_call_et blocker_state_s, b.sql_id blocker_sql_id, w.row_wait_obj# FROM SYS.V_$SESSION w LEFT JOIN SYS.V_$SESSION b ON b.sid=w.blocking_session WHERE w.blocking_session IS NOT NULL ORDER BY w.wait_time_micro DESC FETCH FIRST 30 ROWS ONLY",
	"SELECT l.sid, l.type, l.id1, l.id2, l.lmode, l.request, l.ctime, l.block FROM SYS.V_$LOCK l WHERE l.request>0 OR l.block>0 ORDER BY l.ctime DESC FETCH FIRST 50 ROWS ONLY",
	"SELECT lo.session_id sid, lo.oracle_username, o.owner, o.object_name, o.object_type, lo.locked_mode FROM SYS.V_$LOCKED_OBJECT lo JOIN SYS.DBA_OBJECTS o ON o.object_id=lo.object_id ORDER BY o.owner, o.object_name FETCH FIRST 50 ROWS ONLY",
	"SELECT s.sid, s.serial#, s.username, s.status, TO_CHAR(t.start_date,'YYYY-MM-DD\"T\"HH24:MI:SS') start_time, ROUND((SYSDATE-t.start_date)*86400) txn_age_s, t.used_ublk, t.used_urec, t.status txn_status, s.last_call_et FROM SYS.V_$TRANSACTION t JOIN SYS.V_$SESSION s ON s.taddr=t.addr ORDER BY t.start_date FETCH FIRST 30 ROWS ONLY",
	"SELECT m.tablespace_name, m.used_space, m.tablespace_size, ROUND(m.used_percent,1) used_pct, t.contents, t.status, t.bigfile FROM SYS.DBA_TABLESPACE_USAGE_METRICS m JOIN SYS.DBA_TABLESPACES t ON t.tablespace_name=m.tablespace_name ORDER BY m.used_percent DESC FETCH FIRST 50 ROWS ONLY",
	"SELECT tablespace_name, COUNT(*) files, SUM(bytes) bytes, SUM(maxbytes) maxbytes, SUM(CASE WHEN autoextensible='YES' THEN 1 ELSE 0 END) autoext_files FROM SYS.DBA_DATA_FILES GROUP BY tablespace_name ORDER BY tablespace_name FETCH FIRST 50 ROWS ONLY",
	"SELECT h.file#, h.tablespace_name, h.status, h.error, h.recover, h.fuzzy, h.bytes FROM SYS.V_$DATAFILE_HEADER h WHERE h.error IS NOT NULL OR h.recover='YES' OR h.status NOT IN ('ONLINE','SYSTEM') FETCH FIRST 50 ROWS ONLY",
	"SELECT 'recover_file' src, file# file_no, 0 block_no, 0 blocks, error detail FROM SYS.V_$RECOVER_FILE UNION ALL SELECT 'corruption', file#, block#, blocks, corruption_type FROM SYS.V_$DATABASE_BLOCK_CORRUPTION FETCH FIRST 50 ROWS ONLY",
	"SELECT tablespace_name, total_blocks, used_blocks, free_blocks, max_used_blocks, ROUND(100*used_blocks/NULLIF(total_blocks,0),1) used_pct FROM SYS.V_$SORT_SEGMENT FETCH FIRST 20 ROWS ONLY",
	"SELECT s.sid, s.serial#, s.username, u.tablespace, u.segtype, u.blocks FROM SYS.V_$SORT_USAGE u JOIN SYS.V_$SESSION s ON s.saddr=u.session_addr ORDER BY u.blocks DESC FETCH FIRST 20 ROWS ONLY",
	"SELECT TO_CHAR(begin_time,'YYYY-MM-DD\"T\"HH24:MI:SS') begin_time, undoblks, txncount, maxquerylen, maxconcurrency, unxpblkreucnt, unxpblkrelcnt, ssolderrcnt, nospaceerrcnt, activeblks, unexpiredblks, expiredblks, tuned_undoretention FROM SYS.V_$UNDOSTAT ORDER BY begin_time DESC FETCH FIRST 6 ROWS ONLY",
	"SELECT name, space_limit, space_used, space_reclaimable, number_of_files, ROUND(100*(space_used-space_reclaimable)/NULLIF(space_limit,0),1) pct_used_net FROM SYS.V_$RECOVERY_FILE_DEST FETCH FIRST 5 ROWS ONLY",
	"SELECT file_type, percent_space_used, percent_space_reclaimable, number_of_files FROM SYS.V_$RECOVERY_AREA_USAGE ORDER BY percent_space_used DESC FETCH FIRST 20 ROWS ONLY",
	"SELECT group#, thread#, sequence#, bytes, members, archived, status FROM SYS.V_$LOG ORDER BY group# FETCH FIRST 30 ROWS ONLY",
	"SELECT TO_CHAR(TRUNC(first_time,'HH24'),'YYYY-MM-DD\"T\"HH24') hour_bucket, COUNT(*) switches FROM SYS.V_$LOG_HISTORY WHERE first_time>SYSDATE-1 GROUP BY TRUNC(first_time,'HH24') ORDER BY 1 DESC FETCH FIRST 24 ROWS ONLY",
	"SELECT dest_id, dest_name, status, type, database_mode, recovery_mode, gap_status, SUBSTR(error,1,200) error FROM SYS.V_$ARCHIVE_DEST_STATUS WHERE status<>'INACTIVE' FETCH FIRST 10 ROWS ONLY",
	"SELECT name, value, unit, time_computed FROM SYS.V_$DATAGUARD_STATS FETCH FIRST 20 ROWS ONLY",
	"SELECT event, wait_class, total_waits, total_timeouts, ROUND(time_waited_micro/1e6,1) time_waited_s, ROUND(average_wait*10,2) avg_wait_ms FROM SYS.V_$SYSTEM_EVENT WHERE wait_class<>'Idle' ORDER BY time_waited_micro DESC FETCH FIRST 15 ROWS ONLY",
	"SELECT name, value, unit FROM SYS.V_$PGASTAT WHERE name IN ('aggregate PGA target parameter','aggregate PGA auto target','total PGA allocated','maximum PGA allocated','total PGA inuse','over allocation count','cache hit percentage') FETCH FIRST 20 ROWS ONLY",
	"SELECT name, bytes, resizeable FROM SYS.V_$SGAINFO FETCH FIRST 30 ROWS ONLY",
	"SELECT namespace, gets, ROUND(100*gethitratio,1) get_hit_pct, pins, ROUND(100*pinhitratio,1) pin_hit_pct, reloads, invalidations FROM SYS.V_$LIBRARYCACHE ORDER BY gets DESC FETCH FIRST 20 ROWS ONLY",
	"SELECT s.sid, s.username, st.value open_cursors FROM SYS.V_$SESSTAT st JOIN SYS.V_$STATNAME n ON n.statistic#=st.statistic# JOIN SYS.V_$SESSION s ON s.sid=st.sid WHERE n.name='opened cursors current' AND s.type='USER' ORDER BY st.value DESC FETCH FIRST 10 ROWS ONLY",
	"SELECT sql_id, plan_hash_value, executions, ROUND(elapsed_time/1e6,2) elapsed_s, ROUND(cpu_time/1e6,2) cpu_s, buffer_gets, disk_reads, rows_processed, ROUND(elapsed_time/NULLIF(executions,0)/1000,1) avg_ms FROM SYS.V_$SQLSTATS ORDER BY elapsed_time DESC FETCH FIRST 15 ROWS ONLY",
	"SELECT sid, serial#, opname, target, sofar, totalwork, ROUND(100*sofar/NULLIF(totalwork,0),1) pct, elapsed_seconds, time_remaining, sql_id FROM SYS.V_$SESSION_LONGOPS WHERE totalwork>0 AND sofar<totalwork ORDER BY elapsed_seconds DESC FETCH FIRST 20 ROWS ONLY",
	"SELECT pid, pname, SUBSTR(program,1,200) program, ROUND(pga_used_mem/1048576,1) pga_used_mb, ROUND(pga_alloc_mem/1048576,1) pga_alloc_mb, ROUND(pga_max_mem/1048576,1) pga_max_mb FROM SYS.V_$PROCESS ORDER BY pga_alloc_mem DESC FETCH FIRST 10 ROWS ONLY",
	"SELECT owner, object_type, COUNT(*) invalid_count FROM SYS.DBA_OBJECTS WHERE status='INVALID' AND oracle_maintained='N' GROUP BY owner, object_type ORDER BY invalid_count DESC FETCH FIRST 30 ROWS ONLY",
	"SELECT owner, job_name, status, error#, TO_CHAR(log_date,'YYYY-MM-DD\"T\"HH24:MI:SS') log_date, run_duration FROM SYS.DBA_SCHEDULER_JOB_RUN_DETAILS WHERE status<>'SUCCEEDED' AND log_date>SYSTIMESTAMP-INTERVAL '7' DAY ORDER BY log_date DESC FETCH FIRST 30 ROWS ONLY",
	"SELECT owner, job_name, enabled, state, failure_count, TO_CHAR(last_start_date,'YYYY-MM-DD\"T\"HH24:MI:SS') last_start, TO_CHAR(next_run_date,'YYYY-MM-DD\"T\"HH24:MI:SS') next_run FROM SYS.DBA_SCHEDULER_JOBS WHERE (state IN ('BROKEN','FAILED') OR failure_count>0) AND owner NOT IN ('SYS','ORACLE_OCM') FETCH FIRST 30 ROWS ONLY",
	"SELECT session_key, input_type, status, TO_CHAR(start_time,'YYYY-MM-DD\"T\"HH24:MI:SS') start_time, TO_CHAR(end_time,'YYYY-MM-DD\"T\"HH24:MI:SS') end_time, ROUND(elapsed_seconds) elapsed_s, ROUND(input_bytes/1048576) input_mb FROM SYS.V_$RMAN_BACKUP_JOB_DETAILS ORDER BY start_time DESC FETCH FIRST 10 ROWS ONLY",
	"SELECT username, account_status, TO_CHAR(lock_date,'YYYY-MM-DD') lock_date, TO_CHAR(expiry_date,'YYYY-MM-DD') expiry_date, profile, authentication_type FROM SYS.DBA_USERS WHERE oracle_maintained='N' ORDER BY username FETCH FIRST 50 ROWS ONLY",
	"SELECT name, state, type, total_mb, free_mb, offline_disks FROM SYS.V_$ASM_DISKGROUP FETCH FIRST 20 ROWS ONLY",
	"SELECT TO_CHAR(originating_timestamp,'YYYY-MM-DD\"T\"HH24:MI:SS') ts, message_level, SUBSTR(message_text,1,200) message_text FROM SYS.V_$DIAG_ALERT_EXT WHERE originating_timestamp>SYSTIMESTAMP-INTERVAL '1' DAY AND message_text LIKE '%ORA-%' ORDER BY originating_timestamp DESC FETCH FIRST 20 ROWS ONLY",
	"SELECT name, value, isdefault, ismodified FROM SYS.V_$PARAMETER WHERE name IN ('processes','sessions','open_cursors','sga_target','sga_max_size','pga_aggregate_target','pga_aggregate_limit','memory_target','db_recovery_file_dest_size','undo_retention','undo_management','cpu_count','db_block_size','log_archive_dest_1') ORDER BY name FETCH FIRST 30 ROWS ONLY",
	"SELECT name, value FROM SYS.V_$SYSSTAT WHERE name IN ('user commits','user rollbacks','user calls','parse count (total)','parse count (hard)','execute count','session logical reads','physical reads','physical writes','redo size','sorts (disk)','logons current','logons cumulative') FETCH FIRST 20 ROWS ONLY",
	"SELECT w.waiting_session, w.holding_session, w.lock_type, w.mode_held, w.mode_requested, w.lock_id1, w.lock_id2 FROM SYS.DBA_WAITERS w FETCH FIRST 30 ROWS ONLY",
	OracleVersionSQL,
}

var sqlServerTemplateNames = [len(sqlServerTemplates)]string{
	"version", "sessions_by_client", "connection_count", "blocked_requests", "head_blockers",
	"lock_waits", "waiting_tasks", "deadlocks", "lock_counters", "wait_stats",
	"memory", "memory_counters", "memory_grants_waiting", "tempdb_space", "tempdb_sessions",
	"tempdb_snapshot_txns", "tempdb_files", "log_reuse", "log_usage", "log_files_limited",
	"io_stats", "backups", "agent_failed_jobs", "agent_jobs_disabled", "agent_job_runs",
	"hadr_enabled", "ag_replicas", "ag_databases", "mirroring", "database_state",
	"suspect_pages", "long_transactions", "transaction_log_bytes", "top_cpu_statements", "running_requests",
	"statement_text", "blocked_statement_text", "cpu_ring_buffer", "schedulers", "settings",
	"database_sizes", "volume_space", "probe_version", "probe_agent",
}

var oracleTemplateNames = [len(oracleTemplates)]string{
	"instance_info", "pdb_status", "resource_limits", "resource_limits_pdb", "session_summary",
	"session_origin", "active_waits", "blocking_sessions", "lock_waiters", "locked_objects",
	"long_transactions", "tablespace_usage", "datafile_autoextend", "datafile_status", "recover_and_corruption",
	"temp_usage", "temp_consumers", "undo_usage", "fra_usage", "fra_breakdown",
	"redo_groups", "redo_switch_rate", "archive_dest", "dataguard_stats", "system_events_top",
	"memory_pga", "sga_info", "library_cache", "cursor_usage", "top_sql",
	"session_longops", "process_memory", "invalid_objects", "scheduler_failures", "scheduler_jobs_state",
	"rman_backups", "user_accounts", "asm_diskgroups", "alert_log_errors", "parameters",
	"sysstat_key", "dba_waiters", "probe_version",
}

var (
	oracleServiceName = regexp.MustCompile("^[A-Za-z0-9_.-]{1,128}$")
	s3SQLToken        = regexp.MustCompile(`'(?:[^']|'')*'|[A-Za-z_@][A-Za-z0-9_$#@]*|[0-9]+|[^[:space:]]`)
	s3TOP             = regexp.MustCompile(`(?i)^SELECT[[:space:]]+TOP[[:space:]]*\([[:space:]]*([0-9]+)[[:space:]]*\)`)
	s3Fetch           = regexp.MustCompile(`(?i)FETCH[[:space:]]+FIRST[[:space:]]+([0-9]+)[[:space:]]+ROWS[[:space:]]+ONLY$`)
	sqlServerApproved = s3SQLTemplates(sqlServerTemplates[:], s3TOP)
	oracleApproved    = s3SQLTemplates(oracleTemplates[:], s3Fetch)
)

// ValidOracleServiceName 校验登记的 Oracle 服务名。
func ValidOracleServiceName(value string) bool {
	return oracleServiceName.MatchString(value)
}

// SQL 模板按词元比较，保留字面量和标点。运行时使用预置模板，
// 外部只能调行数上限，无法替换对象、函数、投影或过滤条件。
func s3SQLShape(sql string, limit *regexp.Regexp) (string, int, []int) {
	index := limit.FindStringSubmatchIndex(sql)
	if index == nil {
		return "", 0, nil
	}
	n, err := strconv.Atoi(sql[index[2]:index[3]])
	if err != nil {
		return "", 0, nil
	}
	sql = sql[:index[2]] + "0" + sql[index[3]:]
	tokens := s3SQLToken.FindAllString(sql, -1)
	for i, token := range tokens {
		if !strings.HasPrefix(token, "'") {
			tokens[i] = strings.ToUpper(token)
		}
	}
	return strings.Join(tokens, "\x00"), n, index
}

func s3SQLTemplates(templates []string, limit *regexp.Regexp) map[string]string {
	result := make(map[string]string, len(templates))
	for _, sql := range templates {
		shape, n, _ := s3SQLShape(sql, limit)
		if n < 1 || result[shape] != "" {
			panic("无效或重复的只读 SQL 模板")
		}
		result[shape] = sql
	}
	return result
}

func s3SQLNamedStatement(protocol, name, rows string) (string, *Violation) {
	names, templates, limit := oracleTemplateNames[:], oracleTemplates[:], s3Fetch
	if protocol == ProtocolSQLServer {
		names, templates, limit = sqlServerTemplateNames[:], sqlServerTemplates[:], s3TOP
	}
	index := slices.Index(names, name)
	if index < 0 || name == "" {
		return "", refuseRequest("s3.sql", "sql.template", "该模板名不在组件目录中")
	}
	statement := templates[index]
	if rows == "" {
		return statement, nil
	}
	_, maximum, match := s3SQLShape(statement, limit)
	n, err := strconv.Atoi(rows)
	if err != nil || n < 1 || n > maximum {
		return "", refuseRequest("s3.sql", "sql.rows", "指定的行数须在模板允许范围内")
	}
	return statement[:match[2]] + strconv.Itoa(n) + statement[match[3]:], nil
}

// S3SQLStatement 返回已审定的查询，行数上限最多为该模板的默认值。
func S3SQLStatement(protocol string, r *SQLRequest) (string, *Violation) {
	refusal := refuseRequest("s3.sql", "sql.statement", "只允许目录里的单条、限行 SELECT 和固定投影")
	if r == nil || r.Format != "" || r.Columns != "" || r.Database != "" || len(r.Statement) > 8192 {
		return "", refusal
	}
	var approved map[string]string
	var limit *regexp.Regexp
	switch protocol {
	case ProtocolSQLServer:
		approved, limit = sqlServerApproved, s3TOP
	case ProtocolOracle:
		approved, limit = oracleApproved, s3Fetch
	default:
		return "", refusal
	}
	shape, n, _ := s3SQLShape(strings.TrimSpace(r.Statement), limit)
	stmt, ok := approved[shape]
	if !ok || n < 1 {
		return "", refusal
	}
	switch r.IncludeSensitiveText {
	case "", "false", "true":
	default:
		return "", refusal
	}
	if strings.Contains(stmt, "sys.dm_exec_sql_text(") && r.IncludeSensitiveText != "true" {
		return "", refuseRequest("s3.sql", "sql.include_sensitive_text", "语句摘要模板须显式启用")
	}
	_, maxRows, index := s3SQLShape(stmt, limit)
	if n > maxRows {
		return "", refusal
	}
	return stmt[:index[2]] + strconv.Itoa(n) + stmt[index[3]:], nil
}
