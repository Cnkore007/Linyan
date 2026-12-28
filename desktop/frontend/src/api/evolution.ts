import { req } from "./client";

export interface EvolutionTask {
  id: string;
  title: string;
  revision: number;
  week: string;
  group?: number;
  trigger?: string;
}

export interface EvolutionReplay {
  id: string;
  state: "evaluated" | "provisional" | "rolled_back" | "archived";
  historical_state?: "evaluated" | "provisional" | "rolled_back";
  decision: "eligible" | "keep_baseline";
  proposals?: EvolutionCandidate[];
  variants: {
    name: string;
    category?: EvolutionCandidate["type"];
    operations?: EvolutionCandidate["operation"][];
    blocked?: string;
    checks: {
      case_id: string;
      holdout: boolean;
      round: number;
      passed: boolean;
      critical_failures?: string[];
      defects?: string[];
      execution_ref?: string;
      verification_ref?: string;
    }[];
  }[];
  selected?: string;
  diff?: string;
  created_at: string;
}

export interface AdoptionMetrics {
  evaluatable: number;
  adopted_first_draft: number;
  adopted_after_edit: number;
  unanswered: number;
  failed: number;
  revised: number;
  withdrawn: number;
  adoption_rate: number | null;
}

export interface EvolutionProject {
  adoption?: AdoptionMetrics;
  tasks: EvolutionTask[];
  replays: EvolutionReplay[];
}

export interface EvolutionSelection {
  project_id: string;
  development_task_ids: string[];
  holdout_task_ids: string[];
  expected_revisions: Record<string, number>;
}

export interface EvolutionModel {
  id: string;
  label: string;
}

export interface ProposalEvidence {
  development_cases: number;
  verification_cases: number;
  rework_cases: number;
  correction_cases?: number;
  risk_first_correction_cases?: number;
  change_rows: number;
  pending_rows: number;
  conflict_rows: number;
  checked_jobs: number;
  release_receipts: number;
}

export interface ProposalPreview {
  preview_token: string;
  expires_at: string;
  model_id: string;
  evidence: ProposalEvidence;
}

export interface EvolutionCandidate {
  kind: "general" | "domain";
  type: "no_change" | "workflow_template" | "skill_revision" | "route_preference" | "scoped_memory";
  operation: "keep_baseline" | "review_risks" | "review_evidence" | "risk_first" | "prefer_local_writer" | "reuse_adopted_layout";
  digest: string;
}

export interface GeneratedProposals {
  proposal_token: string;
  expires_at: string;
  candidates: EvolutionCandidate[];
}

export function evolutionSelection(projectID: string, development: EvolutionTask[], holdout: EvolutionTask[]): EvolutionSelection {
  return {
    project_id: projectID,
    development_task_ids: development.map((task) => task.id),
    holdout_task_ids: holdout.map((task) => task.id),
    expected_revisions: Object.fromEntries([...development, ...holdout].map((task) => [task.id, task.revision])),
  };
}

export const evolutionAPI = {
  project: (projectID: string) => req<EvolutionProject>(`/api/evolution?project_id=${encodeURIComponent(projectID)}`),
  proposalModels: (signal: AbortSignal) => req<{ models: EvolutionModel[] | null }>("/api/evolution/proposals/models", { signal }),
  previewProposal: (selection: EvolutionSelection, modelID: string, signal: AbortSignal) => req<ProposalPreview>("/api/evolution/proposals/preview", {
    method: "POST",
    signal,
    body: JSON.stringify({ ...selection, model_id: modelID }),
  }),
  generateProposals: (previewToken: string, signal: AbortSignal) => req<GeneratedProposals>("/api/evolution/proposals", {
    method: "POST",
    signal,
    body: JSON.stringify({ preview_token: previewToken, confirmed: true }),
  }),
  replay: (selection: EvolutionSelection, proposalToken?: string) => req<EvolutionReplay>("/api/evolution/replay", {
    method: "POST",
    body: JSON.stringify({ ...selection, confirmed: true, proposal_token: proposalToken }),
  }),
  change: (projectID: string, replayID: string, action: "trial" | "rollback") => req<EvolutionReplay>(`/api/evolution/replays/${encodeURIComponent(replayID)}/${action}`, {
    method: "POST",
    body: JSON.stringify({ project_id: projectID, confirmed: true }),
  }),
};
