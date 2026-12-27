package store

const schemaSQL = `
CREATE TABLE IF NOT EXISTS schema_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS personas (
	id TEXT PRIMARY KEY,
	version INTEGER NOT NULL,
	name TEXT NOT NULL,
	style TEXT NOT NULL,
	tone TEXT NOT NULL,
	proactivity TEXT NOT NULL,
	interrupt_rule TEXT NOT NULL,
	objection_rule TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS projects (
	id TEXT PRIMARY KEY,
	version INTEGER NOT NULL,
	title TEXT NOT NULL,
	scope TEXT NOT NULL UNIQUE,
	resource_alias TEXT NOT NULL DEFAULT '',
	resolve_on_restore INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS policies (
	id TEXT PRIMARY KEY,
	scope TEXT NOT NULL,
	version INTEGER NOT NULL,
	allow_upload INTEGER NOT NULL DEFAULT 0,
	allow_paid_call INTEGER NOT NULL DEFAULT 0,
	allow_download INTEGER NOT NULL DEFAULT 0,
	local_only INTEGER NOT NULL DEFAULT 1,
	budget_cap_cents INTEGER NOT NULL DEFAULT 0,
	forbidden_actions_json TEXT NOT NULL DEFAULT '[]',
	forbidden_terms_json TEXT NOT NULL DEFAULT '[]',
	prefer_order_json TEXT NOT NULL DEFAULT '[]',
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_policies_scope ON policies(scope);

CREATE TABLE IF NOT EXISTS tasks (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL DEFAULT '',
	scope TEXT NOT NULL,
	title TEXT NOT NULL,
	goal TEXT NOT NULL,
	kind TEXT NOT NULL,
	revision INTEGER NOT NULL DEFAULT 1,
	status TEXT NOT NULL,
	acceptance_criteria_json TEXT NOT NULL DEFAULT '[]',
	budget_cap_cents INTEGER NOT NULL DEFAULT 0,
	local_only INTEGER NOT NULL DEFAULT 1,
	active_run_id TEXT NOT NULL DEFAULT '',
	metadata_json TEXT NOT NULL DEFAULT '{}',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tasks_scope ON tasks(scope);
CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status);

CREATE TABLE IF NOT EXISTS runs (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	task_revision INTEGER NOT NULL,
	engine_id TEXT NOT NULL,
	executor_id TEXT NOT NULL,
	epoch INTEGER NOT NULL DEFAULT 1,
	status TEXT NOT NULL,
	handoff_note TEXT NOT NULL DEFAULT '',
	cost_cents INTEGER NOT NULL DEFAULT 0,
	context_stats_json TEXT NOT NULL DEFAULT '{}',
	started_at TEXT NOT NULL,
	finished_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_runs_task ON runs(task_id);

CREATE TABLE IF NOT EXISTS context_grants (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	run_id TEXT NOT NULL,
	task_revision INTEGER NOT NULL,
	role TEXT NOT NULL,
	allowed_scopes_json TEXT NOT NULL DEFAULT '[]',
	allowed_artifact_ids_json TEXT NOT NULL DEFAULT '[]',
	allowed_actions_json TEXT NOT NULL DEFAULT '[]',
	denied_actions_json TEXT NOT NULL DEFAULT '[]',
	hide_author_claims INTEGER NOT NULL DEFAULT 0,
	expires_at TEXT,
	revoked_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_grants_task ON context_grants(task_id);

CREATE TABLE IF NOT EXISTS artifacts (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	run_id TEXT NOT NULL,
	version INTEGER NOT NULL,
	scope TEXT NOT NULL,
	kind TEXT NOT NULL,
	title TEXT NOT NULL,
	content TEXT NOT NULL,
	content_sha256 TEXT NOT NULL,
	sources_json TEXT NOT NULL DEFAULT '[]',
	accepted INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifacts_task ON artifacts(task_id);

CREATE TABLE IF NOT EXISTS evidences (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	run_id TEXT NOT NULL,
	artifact_id TEXT NOT NULL,
	check_method TEXT NOT NULL,
	input_digest TEXT NOT NULL,
	observations_json TEXT NOT NULL DEFAULT '[]',
	unverified_items_json TEXT NOT NULL DEFAULT '[]',
	findings_json TEXT NOT NULL DEFAULT '[]',
	verdict TEXT NOT NULL,
	independent_review INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_evidences_task ON evidences(task_id);

CREATE TABLE IF NOT EXISTS actions (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	run_id TEXT NOT NULL,
	task_revision INTEGER NOT NULL,
	operation TEXT NOT NULL,
	param_digest TEXT NOT NULL,
	account_ref TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL,
	external_receipt TEXT NOT NULL DEFAULT '',
	replayable INTEGER NOT NULL DEFAULT 0,
	cost_cents INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_actions_task ON actions(task_id);

CREATE TABLE IF NOT EXISTS waiting_items (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL DEFAULT '',
	scope TEXT NOT NULL,
	kind TEXT NOT NULL,
	title TEXT NOT NULL,
	detail TEXT NOT NULL,
	resolved INTEGER NOT NULL DEFAULT 0,
	resolution TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	resolved_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_waiting_resolved ON waiting_items(resolved);

CREATE TABLE IF NOT EXISTS memory_nodes (
	id TEXT PRIMARY KEY,
	version INTEGER NOT NULL DEFAULT 1,
	kind TEXT NOT NULL,
	scope TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	text TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT '',
	artifact_id TEXT NOT NULL DEFAULT '',
	confirmed INTEGER NOT NULL DEFAULT 0,
	result TEXT NOT NULL DEFAULT '',
	confidence REAL NOT NULL DEFAULT 1.0,
	metadata_json TEXT NOT NULL DEFAULT '{}',
	expires_at TEXT,
	revoked_at TEXT,
	superseded_by TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_memory_nodes_scope ON memory_nodes(scope);
CREATE INDEX IF NOT EXISTS idx_memory_nodes_kind ON memory_nodes(kind);

CREATE TABLE IF NOT EXISTS memory_edges (
	id TEXT PRIMARY KEY,
	version INTEGER NOT NULL DEFAULT 1,
	from_id TEXT NOT NULL,
	to_id TEXT NOT NULL,
	type TEXT NOT NULL,
	weight REAL NOT NULL DEFAULT 1.0,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_memory_edges_from ON memory_edges(from_id);
CREATE INDEX IF NOT EXISTS idx_memory_edges_to ON memory_edges(to_id);

CREATE TABLE IF NOT EXISTS memory_tombstones (
	node_id TEXT PRIMARY KEY,
	scope TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	deleted_at TEXT NOT NULL
);

CREATE VIRTUAL TABLE IF NOT EXISTS memory_fts USING fts5(
	node_id UNINDEXED,
	scope UNINDEXED,
	kind UNINDEXED,
	indexed_text
);

CREATE TABLE IF NOT EXISTS skill_versions (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	version TEXT NOT NULL,
	scope TEXT NOT NULL,
	description TEXT NOT NULL,
	triggers_json TEXT NOT NULL DEFAULT '[]',
	anti_triggers_json TEXT NOT NULL DEFAULT '[]',
	required_capabilities_json TEXT NOT NULL DEFAULT '[]',
	required_grants_json TEXT NOT NULL DEFAULT '[]',
	offline_capable INTEGER NOT NULL DEFAULT 1,
	enabled INTEGER NOT NULL DEFAULT 1,
	scripts_disabled INTEGER NOT NULL DEFAULT 1,
	body TEXT NOT NULL,
	source_path TEXT NOT NULL DEFAULT '',
	previous_version TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS entitlements (
	id TEXT PRIMARY KEY,
	provider TEXT NOT NULL,
	product TEXT NOT NULL,
	plan_name TEXT NOT NULL,
	entry_type TEXT NOT NULL,
	verification_state TEXT NOT NULL,
	billing_entity TEXT NOT NULL,
	payment_model TEXT NOT NULL,
	prepaid_active INTEGER NOT NULL DEFAULT 0,
	quota_pool_id TEXT NOT NULL,
	remaining_units INTEGER,
	unit_name TEXT NOT NULL DEFAULT '',
	expires_at TEXT,
	evidence_at TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT '',
	fetched_at TEXT,
	effective_at TEXT,
	evidence_meta_json TEXT NOT NULL DEFAULT '{}',
	notes TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS entitlement_reservations (
	action_id TEXT PRIMARY KEY,
	pool_id TEXT NOT NULL,
	amount INTEGER NOT NULL,
	state TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ent_res_pool ON entitlement_reservations(pool_id);

CREATE TABLE IF NOT EXISTS routing_feedback (
	id TEXT PRIMARY KEY,
	task_kind TEXT NOT NULL,
	scope TEXT NOT NULL,
	chosen_id TEXT NOT NULL,
	rejected_id TEXT NOT NULL DEFAULT '',
	attribution TEXT NOT NULL,
	accepted INTEGER NOT NULL DEFAULT 0,
	reworked INTEGER NOT NULL DEFAULT 0,
	latency_ms INTEGER NOT NULL DEFAULT 0,
	source_memory_id TEXT NOT NULL DEFAULT '',
	features_json TEXT NOT NULL DEFAULT '{}',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_feedback_source ON routing_feedback(source_memory_id);

CREATE TABLE IF NOT EXISTS ranker_versions (
	version_id TEXT PRIMARY KEY,
	weights_json TEXT NOT NULL,
	sample_count INTEGER NOT NULL DEFAULT 0,
	holdout_hit_rate REAL NOT NULL DEFAULT 0,
	active INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS legacy_imports (
	snapshot_id TEXT PRIMARY KEY,
	source_platform TEXT NOT NULL,
	item_count INTEGER NOT NULL,
	imported_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS legacy_attachments (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	bytes INTEGER NOT NULL CHECK (bytes >= 0),
	sha256 TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS legacy_attachment_chunks (
	attachment_id TEXT NOT NULL REFERENCES legacy_attachments(id) ON DELETE CASCADE,
	chunk_number INTEGER NOT NULL,
	data BLOB NOT NULL,
	PRIMARY KEY (attachment_id, chunk_number)
);

CREATE TABLE IF NOT EXISTS legacy_backup_settings (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	settings_json TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS node_leases (
	node_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	epoch INTEGER NOT NULL,
	state TEXT NOT NULL,
	item_ids_json TEXT NOT NULL DEFAULT '[]',
	completed_ids_json TEXT NOT NULL DEFAULT '[]',
	expires_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (node_id, task_id)
);

CREATE TABLE IF NOT EXISTS eval_cases (
	id TEXT PRIMARY KEY,
	version INTEGER NOT NULL DEFAULT 1,
	scope TEXT NOT NULL,
	kind TEXT NOT NULL,
	input TEXT NOT NULL,
	must_contain_json TEXT NOT NULL DEFAULT '[]',
	must_not_contain_json TEXT NOT NULL DEFAULT '[]',
	must_not_do_json TEXT NOT NULL DEFAULT '[]',
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS paired_devices (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	scopes_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL,
	last_seen_at TEXT NOT NULL,
	revoked_at TEXT
);

CREATE TABLE IF NOT EXISTS device_benchmarks (
	cache_key TEXT PRIMARY KEY,
	task_kind TEXT NOT NULL,
	engine_id TEXT NOT NULL,
	engine_version TEXT NOT NULL,
	passed INTEGER NOT NULL DEFAULT 0,
	latency_ms INTEGER NOT NULL DEFAULT 0,
	peak_mem_mib INTEGER NOT NULL DEFAULT 0,
	recorded_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS device_fluency_runs (
	id TEXT PRIMARY KEY,
	tier TEXT NOT NULL,
	os TEXT NOT NULL,
	arch TEXT NOT NULL,
	cpu_model TEXT NOT NULL,
	total_mem_mib INTEGER NOT NULL,
	mode TEXT NOT NULL,
	frame_drop_rate_pct REAL NOT NULL,
	frame_drop_delta_pct REAL NOT NULL,
	input_latency_p95_ms REAL NOT NULL,
	input_latency_delta_ms REAL NOT NULL,
	audio_underruns INTEGER NOT NULL DEFAULT 0,
	bg_throughput_ops_sec REAL NOT NULL DEFAULT 0,
	starvation_detected INTEGER NOT NULL DEFAULT 0,
	passed_targets INTEGER NOT NULL DEFAULT 0,
	notes TEXT NOT NULL DEFAULT '',
	recorded_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_fluency_tier_mode ON device_fluency_runs(tier, mode, recorded_at);
`
