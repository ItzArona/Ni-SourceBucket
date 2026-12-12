import { request } from "./api";
import type { Version } from "./types";

export interface ReleasePatch {
  name?: string;
  channel?: string;
  changelog?: string;
  mc_versions?: string[];
  loaders?: string[];
}

export function updateRelease(projectId: string, versionId: string, input: ReleasePatch): Promise<Version> {
  // The API intentionally forbids changing artifact identity after publication.
  const { name, channel, changelog, mc_versions, loaders } = input;
  return request<Version>(`/projects/${encodeURIComponent(projectId)}/versions/${encodeURIComponent(versionId)}`, { method: "PATCH", body: JSON.stringify({ name, channel, changelog, mc_versions, loaders }) });
}
