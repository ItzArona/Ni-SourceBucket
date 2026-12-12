export type ProjectType =
  | "mod"
  | "modpack"
  | "resourcepack"
  | "shader"
  | "datapack";
export type StorageBackend =
  | "local"
  | "github_release"
  | "github_contents"
  | "github_gist"
  | "cnb_repo"
  | "cnb_release";
export type DownloadPriority = "cnb" | "github" | "local";
export type AutoSync = "all" | "cloud" | "local" | "github" | "cnb" | "off";
export interface StorageOptions {
  backends: StorageBackend[];
  default_storage: StorageBackend;
}
export interface CNBSettings {
  auth_mode: "none" | "pat";
  repo: string;
  branch: string;
  token_configured: boolean;
}
export interface Metadata {
  type: string;
  name: string;
  summary: string;
  version: string;
  mod_id: string;
  loaders: string[] | null;
  mc_versions: string[] | null;
  dependencies: Record<string, string> | null;
  environment: string;
  license: string;
  authors: string[] | null;
  icon: string;
  sha1: string;
  sha512: string;
  size: number;
  warnings: string[] | null;
}
export interface Project {
  id: string;
  slug: string;
  name: string;
  summary: string;
  description: string;
  type: ProjectType;
  icon: string;
  tags: string[] | null;
  mc_versions: string[] | null;
  loaders: string[] | null;
  aggregate_mc_versions?: string[] | null;
  aggregate_loaders?: string[] | null;
  created_at: number;
  updated_at: number;
  version_count: number;
  downloads: number;
}
export interface Version {
  id: string;
  project_id: string;
  name: string;
  version_number: string;
  channel: string;
  changelog: string;
  filename: string;
  size: number;
  sha1: string;
  sha512: string;
  loaders: string[] | null;
  mc_versions: string[] | null;
  metadata: Metadata;
  backend: StorageBackend;
  storage_backends?: StorageBackend[];
  sync_failures?: StorageBackend[];
  created_at: number;
  downloads: number;
}
export interface ApiToken {
  id: string;
  name: string;
  prefix: string;
  actions: string[] | null;
  project_ids: string[] | null;
  ip_allowlist: string[] | null;
  rate_limit: number;
  expires_at: number;
  created_at: number;
  last_used_at: number;
  revoked: boolean;
}
export interface SignedLink {
  id: string;
  version_id: string;
  project_id: string;
  created_by: string;
  expires_at: number;
  max_uses: number;
  uses: number;
  created_at: number;
  revoked: boolean;
  url?: string;
}
export interface Audit {
  id: number;
  actor: string;
  action: string;
  resource: string;
  ip: string;
  status: number;
  created_at: number;
}
export interface SessionStatus {
  initialized: boolean;
  authenticated: boolean;
  user?: {
    username: string;
    display_name?: string;
    avatar?: string;
    avatar_url?: string;
  };
  csrf_token?: string;
  max_upload_bytes?: number;
  version?: string;
}
export interface Dashboard {
  project_count: number;
  version_count: number;
  download_count: number;
  recent_projects: Project[] | null;
  recent_versions: Version[] | null;
  recent_audit?: Audit[] | null;
}
export interface RuntimeSettings {
  public_url: string;
  default_storage: StorageBackend;
  trusted_proxies: string[] | null;
  mcp_enabled: boolean;
  download_priority?: DownloadPriority;
  auto_sync?: AutoSync;
}
export interface GitHubSettings {
  auth_mode: "none" | "pat" | "app";
  repo: string;
  branch: string;
  app_id: string;
  installation_id: string;
  token_configured: boolean;
  private_key_configured: boolean;
}
export interface RepositoryInfo {
  full_name: string;
  private: boolean;
  default_branch: string;
  can_push: boolean;
  auth_mode: string;
}
export interface UploadResult {
  upload_id: string;
  filename: string;
  metadata: Metadata;
  expires_at: number;
}
export type ProjectInput = Pick<
  Project,
  | "name"
  | "slug"
  | "summary"
  | "description"
  | "type"
  | "tags"
  | "icon"
  | "mc_versions"
  | "loaders"
>;
export interface TokenInput {
  name: string;
  actions: string[];
  project_ids: string[];
  ip_allowlist: string[];
  rate_limit: number;
  expires_at: number;
}
