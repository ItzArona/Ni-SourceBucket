import { afterEach, describe, expect, it, vi } from "vitest";
import {
  loadWorkshopRuntime,
  saveWorkshopRuntime,
  mcpEndpoint,
  validateWorkshopRuntime,
} from "./mcpSettings";
afterEach(() => vi.unstubAllGlobals());
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { McpSettingsSection } from "./components/McpSettingsSection";
import { mcpClientExample, mcpCurlExample } from "./mcpSettings";

const endpoint = "https://workshop.example/mcp";

describe("MCP workshop settings", () => {
  it("shows default-disabled authenticated opt-in without a key secret", () => {
    const html = renderToStaticMarkup(
      <MemoryRouter>
        <McpSettingsSection
          enabled={false}
          endpoint={endpoint}
          onChange={() => undefined}
        />
      </MemoryRouter>
    );
    expect(html).toContain("默认关闭");
    expect(html).toContain('class="mcp-endpoint copyable"');
    expect(html).toMatch(/class="[^"]*mcp-example/);
    expect(html).toContain('role="switch"');
    expect(html).not.toContain(" checked=");
    expect(html).toContain("Apikey");
    expect(html).toContain("YOUR_SCOPED_API_TOKEN");
    expect(html).toContain("迭代发布版本号");
    expect(html).toContain("重新命名产物");
    expect(html).toContain("同一 Minecraft 游戏版本");
  });
  it("shows checked state only for explicitly enabled server settings", () => {
    const html = renderToStaticMarkup(
      <MemoryRouter>
        <McpSettingsSection
          enabled
          endpoint={endpoint}
          onChange={() => undefined}
        />
      </MemoryRouter>
    );
    expect(html).toContain('checked=""');
    expect(html).toContain("仍需有效 API Token");
  });
  it("defaults older persisted settings to OFF and rejects invalid boolean shapes", () => {
    const runtime = {
      public_url: "https://workshop.example",
      trusted_proxies: [],
      default_storage: "local" as const,
      mcp_enabled: undefined as unknown as boolean,
    };
    expect(validateWorkshopRuntime(runtime).mcp_enabled).toBe(false);
    expect(() =>
      validateWorkshopRuntime({
        ...runtime,
        mcp_enabled: "yes" as unknown as boolean,
      })
    ).toThrow("不兼容");
    expect(mcpEndpoint(runtime.public_url)).toBe(endpoint);
    expect(mcpEndpoint("https://secret:password@example.test")).toBe("/mcp");
  });
  it("saves real authenticated runtime settings without secrets or stale Cloudflare fields", async () => {
    const runtime = {
      public_url: "https://workshop.example",
      trusted_proxies: ["127.0.0.1/32"],
      default_storage: "local" as const,
      mcp_enabled: false,
    };
    const fetch = vi
      .fn()
      .mockImplementation(
        async () => new Response(JSON.stringify({ data: runtime }))
      );
    vi.stubGlobal("fetch", fetch);
    expect((await loadWorkshopRuntime()).mcp_enabled).toBe(false);
    await saveWorkshopRuntime({ ...runtime, mcp_enabled: true });
    expect(fetch.mock.calls[1][0]).toBe("/api/v1/settings/runtime");
    expect(fetch.mock.calls[1][1].method).toBe("PUT");
    expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({
      ...runtime,
      mcp_enabled: true,
    });
  });
  it("creates parseable client configuration with only a placeholder credential", () => {
    const config = JSON.parse(mcpClientExample(endpoint));
    expect(config.mcpServers.sourcebucket.url).toBe(endpoint);
    expect(config.mcpServers.sourcebucket.headers).toEqual({
      Apikey: "<YOUR_SCOPED_API_TOKEN>",
    });
    expect(mcpCurlExample(endpoint)).toContain("tools/list");
    expect(mcpCurlExample(endpoint)).toContain(endpoint);
  });
});
