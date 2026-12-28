package store

import (
	"context"
	"database/sql"
)

const assetVersionSchema = `
CREATE TABLE IF NOT EXISTS scoped_memory_tombstones (
	node_id TEXT NOT NULL,
	scope TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	deleted_at TEXT NOT NULL,
	PRIMARY KEY (node_id, scope)
);
INSERT OR IGNORE INTO scoped_memory_tombstones(node_id, scope, reason, deleted_at)
SELECT node_id, scope, reason, deleted_at FROM memory_tombstones;
CREATE TABLE IF NOT EXISTS skill_revision_history (
	skill_id TEXT NOT NULL,
	digest TEXT NOT NULL,
	parent_digest TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL,
	imported INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (skill_id, digest)
);
CREATE TABLE IF NOT EXISTS skill_activation_history (
	skill_id TEXT PRIMARY KEY,
	current_digest TEXT NOT NULL,
	previous_digest TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS portable_routing_feedback (
	event_id TEXT PRIMARY KEY,
	scope TEXT NOT NULL,
	model_id TEXT NOT NULL DEFAULT '',
	model_version TEXT NOT NULL DEFAULT '',
	imported INTEGER NOT NULL DEFAULT 0,
	deleted INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS eval_case_memory_sources (
	case_id TEXT NOT NULL REFERENCES eval_cases(id) ON DELETE CASCADE,
	memory_id TEXT NOT NULL,
	PRIMARY KEY (case_id, memory_id)
);
CREATE INDEX IF NOT EXISTS idx_eval_memory_source ON eval_case_memory_sources(memory_id);
CREATE TRIGGER IF NOT EXISTS mark_routing_feedback_deleted AFTER DELETE ON routing_feedback
BEGIN
	INSERT INTO portable_routing_feedback(event_id, scope, deleted) VALUES (OLD.id, OLD.scope, 1)
	ON CONFLICT(event_id) DO UPDATE SET deleted = 1;
END;
`

// AssetTransaction joins a restore transaction when handling nested asset writes.
func (s *Store) AssetTransaction(ctx context.Context, fn func(*Store) error) error {
	if _, inTransaction := s.db.(*sql.Tx); inTransaction {
		return fn(s)
	}
	return s.Transaction(ctx, fn)
}
