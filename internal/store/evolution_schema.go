package store

const evolutionSchema = `
CREATE TABLE IF NOT EXISTS execution_history (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    event_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS execution_history_project ON execution_history(project_id, task_id);
CREATE TABLE IF NOT EXISTS evolution_source_deletions (
    project_id TEXT NOT NULL,
    source_digest TEXT NOT NULL,
    PRIMARY KEY(project_id, source_digest)
);
CREATE TABLE IF NOT EXISTS evolution_replays (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    state TEXT NOT NULL,
    source_digests_json TEXT NOT NULL,
    replay_json TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS evolution_active_project ON evolution_replays(project_id) WHERE state = 'provisional';
CREATE TRIGGER IF NOT EXISTS evolution_remove_waiting_after_replay_delete AFTER DELETE ON evolution_replays BEGIN
    DELETE FROM waiting_items WHERE id = 'evolution-' || OLD.id AND kind = 'evolution_trial';
END;
CREATE TRIGGER IF NOT EXISTS evolution_delete_source AFTER INSERT ON evolution_source_deletions BEGIN
    DELETE FROM execution_history WHERE project_id = NEW.project_id AND EXISTS (
        SELECT 1 FROM json_each(event_json, '$.source_ids') WHERE value = NEW.source_digest
    );
    DELETE FROM evolution_replays WHERE project_id = NEW.project_id AND EXISTS (
        SELECT 1 FROM json_each(source_digests_json) WHERE value = NEW.source_digest
    );
END;
`
