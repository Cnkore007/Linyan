import { req } from "./client";
import type { MemoryEdge, MemoryNode, Skill } from "../types/linyan";

export type MemoryMatchReason = "keyword" | "relation" | "rule" | "scope";

export interface ForgetImpact {
  memory_ids?: string[];
  edge_count?: number;
  feedback_count?: number;
  eval_case_count?: number;
  waiting_count?: number;
}

export interface SkillVersion {
  digest: string;
  parent_digest?: string;
  imported?: boolean;
  skill: Skill & { required_grants?: string[]; required_capabilities?: string[] };
}

export interface LegacySkillConflict {
  skill_id: string;
  current: SkillVersion;
  incoming: SkillVersion;
}

export interface SkillVersions {
  current_digest: string;
  previous_digest?: string;
  versions: SkillVersion[];
}

export const assetAPI = {
  explainMemory: (id: string) => req<{ node: MemoryNode; edges: MemoryEdge[]; impact: ForgetImpact }>(`/api/memory/${encodeURIComponent(id)}/explain`),
  skillVersions: (id: string) => req<SkillVersions>(`/api/skills/${encodeURIComponent(id)}/versions`),
  activateSkillVersion: (id: string, digest: string, previous: string) => req<unknown>(`/api/skills/${encodeURIComponent(id)}/versions/activate`, {
    method: "POST",
    body: JSON.stringify({ digest, expected_current_digest: previous, confirmed: true }),
  }),
};
