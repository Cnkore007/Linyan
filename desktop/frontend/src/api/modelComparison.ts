import { req } from "./client";
import type { ModelSettings, ModelSettingsInput } from "../types/linyan";

export type LocalModel = ModelSettingsInput["local"];
export type SampleRef = { task_id: string; artifact_id: string; version: number };
export type ComparisonSample = SampleRef & { title: string; scope: string; group?: string };

export interface ModelSampleResult {
  passed: boolean;
  checks: { rules: boolean; evidence: boolean; plan: boolean; negative_instructions: boolean };
  findings?: string[];
  plan?: string[];
  draft?: string;
}

export interface ModelComparison {
  comparison_id: string;
  eligible: boolean;
  samples: { sample: SampleRef; old: ModelSampleResult; candidate: ModelSampleResult }[];
}

export const comparisonAPI = {
  samples: () => req<{ samples: ComparisonSample[] }>("/api/settings/models/comparison-samples"),
  compare: (candidate: LocalModel, samples: SampleRef[]) => req<ModelComparison>("/api/settings/models/compare", {
    method: "POST",
    body: JSON.stringify({ candidate, samples }),
  }),
  activate: (comparisonID: string) => req<ModelSettings>("/api/settings/models/activate", {
    method: "POST",
    body: JSON.stringify({ comparison_id: comparisonID, confirmed: true }),
  }),
  rollback: (switchID: string) => req<ModelSettings>("/api/settings/models/rollback", {
    method: "POST",
    body: JSON.stringify({ switch_id: switchID }),
  }),
};
