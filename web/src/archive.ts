import { ApiError, request } from "./api";
import type { Metadata } from "./types";

export interface ArchiveInspection extends Pick<Metadata, "name" | "summary" | "type" | "icon" | "version" | "mod_id" | "loaders" | "mc_versions" | "authors" | "license" | "warnings"> {
  slug: string;
  description: string;
}

export async function inspectArchive(file: File, signal?: AbortSignal): Promise<ArchiveInspection> {
  const body = new FormData();
  body.set("file", file);
  const value = await request<ArchiveInspection>("/projects/inspect", { method: "POST", body, signal });
  if (!value || typeof value.name !== "string" || typeof value.type !== "string" || typeof value.slug !== "string" || typeof value.description !== "string" || ![value.mc_versions, value.loaders, value.warnings].every((list) => list === null || (Array.isArray(list) && list.every((item) => typeof item === "string")))) {
    throw new ApiError("档案检查返回不兼容的元数据，未应用到表单。", 200);
  }
  return value;
}
