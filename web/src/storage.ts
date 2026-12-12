import type { AutoSync, StorageBackend, Version } from "./types";

export const storageLabels: Record<StorageBackend, string> = {
  local: "本地",
  github_contents: "GitHub Repo",
  github_release: "GitHub Releases",
  github_gist: "GitHub Gists",
  cnb_repo: "CNB Repo",
  cnb_release: "CNB Releases",
};

export function storageSource(backend: string): "local" | "github" | "cnb" {
  if (backend.startsWith("github_")) return "github";
  if (backend.startsWith("cnb_")) return "cnb";
  return "local";
}

export function versionBackends(version: Version): StorageBackend[] {
  return [...new Set([version.backend, ...(version.storage_backends ?? [])])];
}

export const syncPolicies: { value: AutoSync; label: string }[] = [
  { value: "all", label: "自动同步到所有可用源" },
  { value: "cloud", label: "自动同步到所有云端源（GitHub & CNB）" },
  { value: "local", label: "自动同步到本地" },
  { value: "github", label: "自动同步到 GitHub" },
  { value: "cnb", label: "自动同步到 CNB" },
  { value: "off", label: "自动同步关闭" },
];

export function availableSyncPolicies(primary: StorageBackend, available: StorageBackend[]) {
  const source = storageSource(primary);
  return syncPolicies.filter(({ value }) =>
    value === "off" || value === "all" || value === "cloud" ||
    value !== source && available.some((backend) => storageSource(backend) === value));
}
