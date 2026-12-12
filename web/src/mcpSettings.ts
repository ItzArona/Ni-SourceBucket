import { ApiError, request } from "./api";
import type { StorageBackend } from "./types";

export interface WorkshopRuntime {
  public_url: string;
  trusted_proxies: string[] | null;
  default_storage: StorageBackend;
  mcp_enabled: boolean;
}

export function validateWorkshopRuntime(
  value: WorkshopRuntime
): WorkshopRuntime {
  if (
    !value ||
    typeof value.public_url !== "string" ||
    ![
      "local",
      "github_release",
      "github_contents",
      "github_gist",
      "cnb_repo",
      "cnb_release",
    ].includes(value.default_storage) ||
    !(
      value.trusted_proxies === null ||
      (Array.isArray(value.trusted_proxies) &&
        value.trusted_proxies.every((item) => typeof item === "string"))
    ) ||
    !(value.mcp_enabled === undefined || typeof value.mcp_enabled === "boolean")
  ) {
    throw new ApiError(
      "工坊设置返回不兼容的数据，已停止编辑以免覆盖真实设置。",
      200
    );
  }
  return {
    public_url: value.public_url,
    trusted_proxies: value.trusted_proxies,
    default_storage: value.default_storage,
    mcp_enabled: value.mcp_enabled ?? false,
  };
}

export async function loadWorkshopRuntime(): Promise<WorkshopRuntime> {
  return validateWorkshopRuntime(
    await request<WorkshopRuntime>("/settings/runtime")
  );
}

export async function saveWorkshopRuntime(
  value: WorkshopRuntime
): Promise<WorkshopRuntime> {
  return validateWorkshopRuntime(
    await request<WorkshopRuntime>("/settings/runtime", {
      method: "PUT",
      body: JSON.stringify(validateWorkshopRuntime(value)),
    })
  );
}

export function mcpEndpoint(publicUrl: string): string {
  try {
    const url = new URL(publicUrl);
    if (
      !["http:", "https:"].includes(url.protocol) ||
      url.username ||
      url.password
    )
      return "/mcp";
    return `${url.origin}/mcp`;
  } catch {
    return "/mcp";
  }
}

export function mcpClientExample(endpoint: string): string {
  return JSON.stringify(
    {
      mcpServers: {
        sourcebucket: {
          url: endpoint,
          headers: { Apikey: "<YOUR_SCOPED_API_TOKEN>" },
        },
      },
    },
    null,
    2
  );
}

export function mcpCurlExample(endpoint: string): string {
  const address = endpoint.replace(/[\r\n]/g, "");
  return `curl --request POST '${address.replace(
    /'/g,
    "%27"
  )}' \\\n  --header 'Content-Type: application/json' \\\n  --header 'Apikey: <YOUR_SCOPED_API_TOKEN>' \\\n  --data '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`;
}
