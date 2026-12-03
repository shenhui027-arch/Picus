package managed

// Keep the API's delivery projection separate from the sealed payload read by the worker.
const deliverySelect = `SELECT d.id, d.target_id, t.kind, t.device_id, dev.name AS device_name,
	d.sha256, d.size, d.status, d."trigger", d.requested_by, d.requested_by_id, d.requested_at, d.desired_version,
	d.decided_by, d.decided_at, d.decision_note, d.auto_approved, d.self_approval,
	d.result_code, d.result_message, d.previous_sha256, d.finished_at, d.started_before_disable
	FROM managed_deliveries d
	JOIN managed_targets t ON t.id = d.target_id
	JOIN devices dev ON dev.id = t.device_id`

const targetSelect = `SELECT t.id, t.kind, t.device_id, dev.name AS device_name, t.auto_approve,
	t.enabled, t.created_by, t.created_at, t.updated_by, t.updated_at,
	COALESCE((SELECT d.sha256 FROM managed_deliveries d
		WHERE d.target_id = t.id AND d.status = 'applied' ORDER BY d.id DESC LIMIT 1), '') AS applied_sha256
	FROM managed_targets t JOIN devices dev ON dev.id = t.device_id`

const deliveryPurpose = "managed.delivery"
