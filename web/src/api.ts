import type {
  ApiToken,
  CNBSettings,
  StorageOptions,
  StorageBackend,
  GitHubSettings,
  Project,
  ProjectInput,
  RepositoryInfo,
  RuntimeSettings,
  SessionStatus,
  SignedLink,
  TokenInput,
  Version,
} from "./types";
import { errorMessage, storageWriteError } from "./errorMessages";
import { storageLabels } from "./storage";

export class ApiError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(errorMessage(message, status));
    this.name = "ApiError";
    this.status = status;
  }
}
let csrfToken = "";
export function setCsrfToken(token: string | undefined) {
  csrfToken = token ?? "";
}
export function clearCredentials() {
  csrfToken = "";
}

export async function request<T>(
  path: string,
  options: RequestInit = {}
): Promise<T> {
  if (!path.startsWith("/") || path.startsWith("//"))
    throw new ApiError("不允许跨站 API 请求", 0);
  const method = (options.method ?? "GET").toUpperCase();
  const headers = new Headers(options.headers);
  headers.set("Accept", "application/json");
  if (options.body && !(options.body instanceof FormData))
    headers.set("Content-Type", "application/json");
  if (!["GET", "HEAD", "OPTIONS"].includes(method) && csrfToken)
    headers.set("X-CSRF-Token", csrfToken);
  let response: Response;
  try {
    response = await fetch(`/api/v1${path}`, {
      ...options,
      method,
      headers,
      credentials: "same-origin",
      redirect: "error",
      cache: "no-store",
    });
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError")
      throw error;
    throw new ApiError("无法连接服务器", 0);
  }
  if (response.status === 204) return undefined as T;
  let payload: unknown;
  try {
    payload = await response.json();
  } catch {
    // Treat a 502 gateway page like a missing error envelope.
    if (response.status !== 502)
      throw new ApiError(
        `服务器未返回有效 JSON（HTTP ${response.status}）`,
        response.status
      );
  }
  const envelope =
    payload && typeof payload === "object"
      ? (payload as { data?: T; error?: unknown })
      : null;
  if (!response.ok || (envelope && "error" in envelope)) {
    const message = typeof envelope?.error === "string" ? envelope.error : "";
    if (
      response.status === 502 &&
      method === "POST" &&
      /^\/projects\/[^/]+\/versions(?:\/[^/]+\/sync)?$/.test(path)
    )
      throw new ApiError(storageWriteError(message), response.status);
    throw new ApiError(message, response.status);
  }
  if (!envelope || !Object.prototype.hasOwnProperty.call(envelope, "data"))
    throw new ApiError("API 响应缺少 data 字段", response.status);
  return envelope.data as T;
}
const json = (method: string, body?: unknown): RequestInit => ({
  method,
  ...(body === undefined ? {} : { body: JSON.stringify(body) }),
});
const id = encodeURIComponent;

function runtimeConfig(value: RuntimeSettings): RuntimeSettings {
  if (
    !value ||
    typeof value.public_url !== "string" ||
    typeof value.default_storage !== "string" ||
    (value.trusted_proxies !== undefined &&
      !(Array.isArray(value.trusted_proxies) || value.trusted_proxies === null))
  ) {
    throw new ApiError(
      "设置 API 返回不兼容的运行时配置。为避免覆盖，已停止编辑。",
      200
    );
  }
  return value;
}
function githubConfig(value: GitHubSettings): GitHubSettings {
  if (
    !value ||
    !["none", "pat", "app"].includes(value.auth_mode) ||
    typeof value.repo !== "string" ||
    typeof value.branch !== "string" ||
    typeof value.token_configured !== "boolean" ||
    typeof value.private_key_configured !== "boolean"
  ) {
    throw new ApiError(
      "GitHub 设置 API 缺少安全配置状态。为避免误改已有凭证，已停止编辑。",
      200
    );
  }
  return value;
}

function storageConfig(value: StorageOptions): StorageOptions {
  if (
    !value ||
    !Array.isArray(value.backends) ||
    !value.backends.includes("local") ||
    !value.backends.every((backend) =>
      Object.prototype.hasOwnProperty.call(storageLabels, backend)
    ) ||
    !value.backends.includes(value.default_storage)
  ) {
    throw new ApiError(
      "可用存储返回不兼容的数据，已停止编辑以免选择错误来源",
      200
    );
  }
  return value;
}

export const api = {
  status: async (signal?: AbortSignal): Promise<SessionStatus> => {
    const boot = await request<{
      initialized: boolean;
      max_upload_bytes?: number;
      version?: string;
    }>("/bootstrap/status", { signal });
    if (typeof boot.initialized !== "boolean")
      throw new ApiError("初始化 API 返回不兼容的状态。", 200);
    if (!boot.initialized) return { ...boot, authenticated: false };
    try {
      const me = await request<{
        username: string;
        display_name?: string;
        avatar?: string;
        avatar_url?: string;
        csrf_token?: string;
      }>("/auth/me", { signal });
      if (!me.username) throw new ApiError("会话 API 未返回用户名。", 200);
      return {
        ...boot,
        authenticated: true,
        user: {
          username: me.username,
          display_name: me.display_name,
          avatar: me.avatar,
          avatar_url: me.avatar_url,
        },
        csrf_token: me.csrf_token,
      };
    } catch (error) {
      if (error instanceof ApiError && error.status === 401)
        return { ...boot, authenticated: false };
      throw error;
    }
  },
  setup: (body: { username: string; password: string; setup_token: string }) =>
    request<void>("/bootstrap", json("POST", body)),
  login: (body: { username: string; password: string }) =>
    request<void>("/auth/login", json("POST", body)),
  logout: () => request<void>("/auth/logout", json("POST")),
  projects: () => request<Project[]>("/projects"),
  project: async (projectId: string) => {
    const [project, versions] = await Promise.all([
      request<Project>(`/projects/${id(projectId)}`),
      request<Version[] | null>(`/projects/${id(projectId)}/versions`),
    ]);
    return { project, versions };
  },
  createProject: (body: ProjectInput) =>
    request<Project>("/projects", json("POST", body)),
  updateProject: (projectId: string, body: ProjectInput) =>
    request<Project>(`/projects/${id(projectId)}`, json("PATCH", body)),
  deleteProject: (projectId: string) =>
    request<void>(`/projects/${id(projectId)}`, json("DELETE")),
  uploadVersion: (projectId: string, body: FormData) =>
    request<Version>(`/projects/${id(projectId)}/versions`, {
      method: "POST",
      body,
    }),
  publishVersion: (projectId: string, versionId: string) =>
    request<Version>(
      `/projects/${id(projectId)}/versions/${id(versionId)}/publish`,
      json("POST", {})
    ),
  downloadUrl: (projectId: string, versionId: string) =>
    `/api/v1/projects/${id(projectId)}/versions/${id(versionId)}/download`,
  tokens: () => request<ApiToken[]>("/tokens"),
  createToken: (body: TokenInput) =>
    request<{ token: ApiToken; secret: string }>("/tokens", json("POST", body)),
  revokeToken: (tokenId: string) =>
    request<void>(`/tokens/${id(tokenId)}`, json("DELETE")),
  links: (versionId: string) =>
    request<SignedLink[]>(`/signed-links?version_id=${id(versionId)}`),
  createLink: (
    versionId: string,
    body: { project_id: string; expires_at: number; max_uses: number }
  ) =>
    request<SignedLink>(
      "/signed-links",
      json("POST", { ...body, version_id: versionId })
    ),
  revokeLink: (linkId: string) =>
    request<void>(`/signed-links/${id(linkId)}`, json("DELETE")),
  runtime: async () =>
    runtimeConfig(await request<RuntimeSettings>("/settings/runtime")),
  saveRuntime: (body: RuntimeSettings) =>
    request<RuntimeSettings>("/settings/runtime", json("PUT", body)),
  github: async () =>
    githubConfig(await request<GitHubSettings>("/settings/github")),
  saveGithub: (
    body: GitHubSettings & { token?: string; private_key?: string }
  ) => {
    const {
      token_configured: _token,
      private_key_configured: _key,
      ...input
    } = body;
    return request<GitHubSettings>("/settings/github", json("PUT", input));
  },
  testGithub: () =>
    request<{ ok: boolean; message?: string; repository?: RepositoryInfo }>(
      "/settings/github/test",
      json("POST")
    ),
  storageOptions: async () =>
    storageConfig(await request<StorageOptions>("/settings/storage")),
  cnb: async () => {
    const value = await request<CNBSettings>("/settings/cnb");
    if (
      !value ||
      !["none", "pat"].includes(value.auth_mode) ||
      typeof value.repo !== "string" ||
      typeof value.branch !== "string" ||
      typeof value.token_configured !== "boolean"
    ) {
      throw new ApiError("CNB 设置返回不兼容的数据，已停止编辑以保护凭据", 200);
    }
    return value;
  },
  saveCnb: (body: CNBSettings & { token?: string }) => {
    const { token_configured: _token, ...input } = body;
    return request<CNBSettings>("/settings/cnb", json("PUT", input));
  },
  testCnb: () =>
    request<{ ok: boolean; repository: RepositoryInfo }>(
      "/settings/cnb/test",
      json("POST")
    ),
  syncVersion: (
    projectId: string,
    versionId: string,
    backend: StorageBackend
  ) =>
    request<Version>(
      `/projects/${id(projectId)}/versions/${id(versionId)}/sync`,
      json("POST", { backend })
    ),
  repositories: () =>
    request<RepositoryInfo[]>("/settings/github/repositories"),
};
