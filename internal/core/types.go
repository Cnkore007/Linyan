package core

import "time"

// Scope defines the isolation boundary for policies, memories, skills, and tasks.
type Scope string

const (
	ScopePersonal Scope = "personal"
	ScopeSpace    Scope = "space"
	ScopeProject  Scope = "project"
	ScopeTask     Scope = "task"
)

// ScopeLevel returns the precedence level of a scope (higher = narrower).
func ScopeLevel(s string) int {
	switch {
	case s == string(ScopePersonal) || s == "personal":
		return 1
	case s == string(ScopeSpace) || len(s) > 6 && s[:6] == "space:":
		return 2
	case s == string(ScopeProject) || len(s) > 8 && s[:8] == "project:":
		return 3
	case s == string(ScopeTask) || len(s) > 5 && s[:5] == "task:":
		return 4
	default:
		// Treat unknown client/project identifiers as isolated project scopes.
		return 3
	}
}

// MatchesScope reports whether targetScope is visible from allowedScope.
// Personal scope is visible to all scopes; isolated project/client scopes only match themselves.
func MatchesScope(targetScope, allowedScope string) bool {
	if targetScope == "" || allowedScope == "" {
		return false
	}
	if targetScope == allowedScope {
		return true
	}
	return targetScope == string(ScopePersonal)
}

// Persona holds the user's chosen communication style and interruption rules.
type Persona struct {
	ID            string    `json:"id"`
	Version       int       `json:"version"`
	Name          string    `json:"name"`
	Style         string    `json:"style"`
	Tone          string    `json:"tone"`
	Proactivity   string    `json:"proactivity"`
	InterruptRule string    `json:"interrupt_rule"`
	ObjectionRule string    `json:"objection_rule"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Project represents a workspace/client context with isolated scope.
type Project struct {
	ID               string    `json:"id"`
	Version          int       `json:"version"`
	Title            string    `json:"title"`
	Scope            string    `json:"scope"`
	ResourceAlias    string    `json:"resource_alias,omitempty"`
	ResolveOnRestore bool      `json:"resolve_on_restore"`
	CreatedAt        time.Time `json:"created_at"`
}

// Policy defines versioned security, privacy, and budget constraints.
type Policy struct {
	ID               string    `json:"id"`
	Scope            string    `json:"scope"`
	Version          int       `json:"version"`
	AllowUpload      bool      `json:"allow_upload"`
	AllowPaidCall    bool      `json:"allow_paid_call"`
	AllowDownload    bool      `json:"allow_download"`
	LocalOnly        bool      `json:"local_only"`
	BudgetCapCents   int64     `json:"budget_cap_cents"` // -1 means unset; 0 means strictly zero extra spend.
	ForbiddenActions []string  `json:"forbidden_actions,omitempty"`
	ForbiddenTerms   []string  `json:"forbidden_terms,omitempty"`
	PreferOrder      []string  `json:"prefer_order,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// TaskKind enumerates supported task workflows.
type TaskKind string

const (
	TaskKindWeeklyReport TaskKind = "weekly_report"
	TaskKindExpenseAudit TaskKind = "expense_audit"
	TaskKindShortVideo   TaskKind = "short_video"
	TaskKindGeneral      TaskKind = "general"
)

// TaskStatus represents the lifecycle state of a Task.
type TaskStatus string

const (
	TaskStatusPending     TaskStatus = "pending"
	TaskStatusRunning     TaskStatus = "running"
	TaskStatusWaitingUser TaskStatus = "waiting_user"
	TaskStatusPaused      TaskStatus = "paused"
	TaskStatusCompleted   TaskStatus = "completed"
	TaskStatusFailed      TaskStatus = "failed"
	TaskStatusCancelled   TaskStatus = "cancelled"
)

// Task owns the user goal, revision, scope, and artifacts across executor switches.
type Task struct {
	ID                 string         `json:"id"`
	ProjectID          string         `json:"project_id,omitempty"`
	Scope              string         `json:"scope"`
	Title              string         `json:"title"`
	Goal               string         `json:"goal"`
	Kind               TaskKind       `json:"kind"`
	Revision           int            `json:"revision"`
	Status             TaskStatus     `json:"status"`
	AcceptanceCriteria []string       `json:"acceptance_criteria,omitempty"`
	BudgetCapCents     int64          `json:"budget_cap_cents"`
	LocalOnly          bool           `json:"local_only"`
	ActiveRunID        string         `json:"active_run_id,omitempty"`
	Metadata           map[string]any `json:"metadata,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

// ContextStats tracks byte-level overhead separately per stage.
type ContextStats struct {
	RoutingBytes    int `json:"routing_bytes"`
	SkillMetaBytes  int `json:"skill_meta_bytes"`
	SkillBodyBytes  int `json:"skill_body_bytes"`
	ToolSchemaBytes int `json:"tool_schema_bytes"`
	RetryBytes      int `json:"retry_bytes"`
	OfflineBytes    int `json:"offline_bytes"`
	CacheHitBytes   int `json:"cache_hit_bytes"`
}

// TotalInjectedBytes returns the active prompt/context bytes injected for a run.
func (c ContextStats) TotalInjectedBytes() int {
	return c.RoutingBytes + c.SkillMetaBytes + c.SkillBodyBytes + c.ToolSchemaBytes + c.RetryBytes
}

// Run represents one executor attempt for a Task revision.
type Run struct {
	ID           string       `json:"id"`
	TaskID       string       `json:"task_id"`
	TaskRevision int          `json:"task_revision"`
	EngineID     string       `json:"engine_id"`
	ExecutorID   string       `json:"executor_id"`
	Epoch        int64        `json:"epoch"`
	Status       TaskStatus   `json:"status"`
	HandoffNote  string       `json:"handoff_note,omitempty"`
	CostCents    int64        `json:"cost_cents"`
	ContextStats ContextStats `json:"context_stats"`
	StartedAt    time.Time    `json:"started_at"`
	FinishedAt   *time.Time   `json:"finished_at,omitempty"`
}

// ContextGrant declares the exact read/action permissions granted to a single run.
type ContextGrant struct {
	ID                 string     `json:"id"`
	TaskID             string     `json:"task_id"`
	RunID              string     `json:"run_id"`
	TaskRevision       int        `json:"task_revision"`
	Role               string     `json:"role"` // "author" or "reviewer"
	AllowedScopes      []string   `json:"allowed_scopes,omitempty"`
	AllowedArtifactIDs []string   `json:"allowed_artifact_ids,omitempty"`
	AllowedActions     []string   `json:"allowed_actions,omitempty"`
	DeniedActions      []string   `json:"denied_actions,omitempty"`
	HideAuthorClaims   bool       `json:"hide_author_claims"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
	RevokedAt          *time.Time `json:"revoked_at,omitempty"`
}

// Artifact stores a versioned output produced by a Run.
type Artifact struct {
	ID            string    `json:"id"`
	TaskID        string    `json:"task_id"`
	RunID         string    `json:"run_id"`
	Version       int       `json:"version"`
	Scope         string    `json:"scope"`
	Kind          string    `json:"kind"`
	Title         string    `json:"title"`
	Content       string    `json:"content"`
	ContentSHA256 string    `json:"content_sha256"`
	Sources       []string  `json:"sources,omitempty"`
	Accepted      bool      `json:"accepted"`
	CreatedAt     time.Time `json:"created_at"`
}

// EvidenceFinding describes a concrete verification issue or confirmation.
type EvidenceFinding struct {
	Severity       string `json:"severity"` // "info", "warn", "error"
	Code           string `json:"code"`
	Message        string `json:"message"`
	Snippet        string `json:"snippet,omitempty"`
	Recommendation string `json:"recommendation,omitempty"`
}

// Evidence records verification method, digest, observations, and verdict.
type Evidence struct {
	ID                    string            `json:"id"`
	TaskID                string            `json:"task_id"`
	RunID                 string            `json:"run_id"`
	ArtifactID            string            `json:"artifact_id"`
	ArtifactVersion       int               `json:"artifact_version,omitempty"`
	ArtifactContentSHA256 string            `json:"artifact_content_sha256,omitempty"`
	CheckMethod           string            `json:"check_method"`
	InputDigest           string            `json:"input_digest"`
	Observations          []string          `json:"observations,omitempty"`
	UnverifiedItems       []string          `json:"unverified_items,omitempty"`
	Findings              []EvidenceFinding `json:"findings,omitempty"`
	Verdict               string            `json:"verdict"` // "pass", "warn", "fail"
	IndependentReview     bool              `json:"independent_review"`
	CreatedAt             time.Time         `json:"created_at"`
}

// ActionState tracks external/committed side-effect execution state.
type ActionState string

const (
	ActionPlanned     ActionState = "planned"
	ActionReserved    ActionState = "reserved"
	ActionSubmitted   ActionState = "submitted"
	ActionCompleted   ActionState = "completed"
	ActionUnknown     ActionState = "unknown"
	ActionCancelled   ActionState = "cancelled"
	ActionInvalidated ActionState = "invalidated"
)

// Action tracks an idempotent operation bound to a task revision.
type Action struct {
	ID              string      `json:"id"`
	TaskID          string      `json:"task_id"`
	RunID           string      `json:"run_id"`
	TaskRevision    int         `json:"task_revision"`
	Operation       string      `json:"operation"`
	ParamDigest     string      `json:"param_digest"`
	AccountRef      string      `json:"account_ref,omitempty"`
	State           ActionState `json:"state"`
	ExternalReceipt string      `json:"external_receipt,omitempty"`
	Replayable      bool        `json:"replayable"`
	CostCents       int64       `json:"cost_cents"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

// WaitingItem represents an item in the user's "等你处理" queue.
type WaitingItem struct {
	ID         string     `json:"id"`
	TaskID     string     `json:"task_id,omitempty"`
	Scope      string     `json:"scope"`
	Kind       string     `json:"kind"` // "approval", "missing_evidence", "reconcile_receipt", "confirm_preference"
	Title      string     `json:"title"`
	Detail     string     `json:"detail"`
	Resolved   bool       `json:"resolved"`
	Resolution string     `json:"resolution,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

// MemoryKind represents the FluxMem three-layer taxonomy.
type MemoryKind string

const (
	MemorySemantic   MemoryKind = "semantic"
	MemoryEpisodic   MemoryKind = "episodic"
	MemoryProcedural MemoryKind = "procedural"
)

// EdgeType represents relationships between FluxMem nodes.
type EdgeType string

const (
	EdgeGround     EdgeType = "GroundEdge"
	EdgeDistill    EdgeType = "DistillEdge"
	EdgeStepLink   EdgeType = "StepLinkEdge"
	EdgeSupersedes EdgeType = "SupersedesEdge"
	EdgeConflicts  EdgeType = "ConflictsEdge"
	EdgeRevokes    EdgeType = "RevokesEdge"
)

// MemoryNode represents a scoped fact, episode, or procedure.
type MemoryNode struct {
	ID           string         `json:"id"`
	Version      int            `json:"version"`
	Kind         MemoryKind     `json:"kind"`
	Scope        string         `json:"scope"`
	Title        string         `json:"title,omitempty"`
	Text         string         `json:"text"`
	Source       string         `json:"source,omitempty"`
	ArtifactID   string         `json:"artifact_id,omitempty"`
	Confirmed    bool           `json:"confirmed"`
	Result       string         `json:"result,omitempty"`
	Confidence   float64        `json:"confidence"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	ExpiresAt    *time.Time     `json:"expires_at,omitempty"`
	RevokedAt    *time.Time     `json:"revoked_at,omitempty"`
	SupersededBy string         `json:"superseded_by,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// MemoryEdge links two FluxMem nodes.
type MemoryEdge struct {
	ID        string    `json:"id"`
	Version   int       `json:"version"`
	FromID    string    `json:"from"`
	ToID      string    `json:"to"`
	Type      EdgeType  `json:"type"`
	Weight    float64   `json:"weight"`
	CreatedAt time.Time `json:"created_at"`
}

// MemoryTombstone records a deleted memory node to prevent silent resurrection during backup merge.
type MemoryTombstone struct {
	NodeID    string    `json:"node_id"`
	Scope     string    `json:"scope"`
	Reason    string    `json:"reason,omitempty"`
	DeletedAt time.Time `json:"deleted_at"`
}

// CandidateExclusion explains why a candidate engine or route was skipped.
type CandidateExclusion struct {
	Candidate string `json:"candidate"`
	Reason    string `json:"reason"`
}

// RouteDecision explains "为什么选择 / 可能扣哪里 / 还缺什么".
type RouteDecision struct {
	Selected              string               `json:"selected"`
	Mode                  string               `json:"mode"` // "local_completed", "authorized_cloud", "manual_handoff", "waiting_confirmation"
	WhyChosen             string               `json:"why_chosen"`
	PotentialChargeSource string               `json:"potential_charge_source"`
	MissingItems          []string             `json:"missing_items,omitempty"`
	ExcludedCandidates    []CandidateExclusion `json:"excluded_candidates,omitempty"`
	EstimatedCostCents    int64                `json:"estimated_cost_cents"`
	EvidenceAt            time.Time            `json:"evidence_at"`
}

// CapabilityRequest is a chat-format-independent task capability request.
type CapabilityRequest struct {
	RequestID          string         `json:"request_id"`
	Operation          string         `json:"operation"`
	OperationVersion   string         `json:"operation_version"`
	TaskID             string         `json:"task_id"`
	TaskRevision       int            `json:"task_revision"`
	Scope              string         `json:"scope"`
	Inputs             map[string]any `json:"inputs"`
	InputRefs          []string       `json:"input_refs,omitempty"`
	OutputConstraints  []string       `json:"output_constraints,omitempty"`
	AcceptanceCriteria []string       `json:"acceptance_criteria,omitempty"`
	LocalOnly          bool           `json:"local_only"`
	AllowUpload        bool           `json:"allow_upload"`
	AllowPaidCall      bool           `json:"allow_paid_call"`
	BudgetCapCents     int64          `json:"budget_cap_cents"`
	TimeoutSeconds     int            `json:"timeout_seconds"`
	PreferredEngineID  string         `json:"preferred_engine_id,omitempty"`
	BillingEntity      string         `json:"billing_entity,omitempty"`
	Deterministic      bool           `json:"deterministic"`
}

// ExecutionPlan is produced by the router before running an adapter.
type ExecutionPlan struct {
	EngineID          string        `json:"engine_id"`
	ComponentVersion  string        `json:"component_version"`
	ExecutionLocation string        `json:"execution_location"` // "local", "home_host", "authorized_cloud", "manual"
	RequiredGrants    []string      `json:"required_grants,omitempty"`
	EstimatedMemMiB   int           `json:"estimated_mem_mib"`
	CostUpperCents    int64         `json:"cost_upper_cents"`
	Decision          RouteDecision `json:"decision"`
	EvidenceAt        time.Time     `json:"evidence_at"`
}

// ExecutionReceipt is returned by every adapter without requiring natural-language parsing.
type ExecutionReceipt struct {
	Status           string         `json:"status"` // "completed", "partial", "waiting_user", "failed", "unknown"
	EngineID         string         `json:"engine_id"`
	ArtifactTitle    string         `json:"artifact_title,omitempty"`
	ArtifactContent  string         `json:"artifact_content,omitempty"`
	ArtifactKind     string         `json:"artifact_kind,omitempty"`
	Sources          []string       `json:"sources,omitempty"`
	CommittedActions []Action       `json:"committed_actions,omitempty"`
	Observations     []string       `json:"observations,omitempty"`
	UnverifiedItems  []string       `json:"unverified_items,omitempty"`
	Data             map[string]any `json:"data,omitempty"`
	CostCents        int64          `json:"cost_cents"`
	DurationMs       int64          `json:"duration_ms"`
	ContextStats     ContextStats   `json:"context_stats"`
	ErrorMessage     string         `json:"error_message,omitempty"`
}

// NodeLease supports single-writer epoch-fenced scheduling across hosts.
type NodeLease struct {
	NodeID       string    `json:"node_id"`
	TaskID       string    `json:"task_id"`
	Epoch        int64     `json:"epoch"`
	State        string    `json:"state"` // "active", "offline", "released", "revoked"
	ItemIDs      []string  `json:"item_ids,omitempty"`
	CompletedIDs []string  `json:"completed_ids,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}
