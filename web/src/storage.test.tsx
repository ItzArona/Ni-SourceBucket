import { afterEach, describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { api, clearCredentials, setCsrfToken } from "./api";
import {
  availableSyncPolicies,
  storageLabels,
  storageSource,
  versionBackends,
} from "./storage";
import { StorageLocations } from "./components/StorageLocations";
import type { StorageBackend, Version } from "./types";

const all = Object.keys(storageLabels) as StorageBackend[];
const version = {
  backend: "local",
  storage_backends: [
    "local",
    "cnb_repo",
    "cnb_release",
    "github_contents",
    "github_release",
    "github_gist",
  ],
} as Version;
function response(data: unknown) {
  return new Response(JSON.stringify({ data }), {
    headers: { "Content-Type": "application/json" },
  });
}
afterEach(() => {
  vi.unstubAllGlobals();
  clearCredentials();
});

describe("storage source policies", () => {
  it("groups backends by provider and preserves old single-copy versions", () => {
    for (const backend of all) {
      expect(storageSource(backend)).toBe(
        backend.startsWith("cnb_")
          ? "cnb"
          : backend.startsWith("github_")
          ? "github"
          : "local"
      );
    }
    expect(versionBackends({ backend: "local" } as Version)).toEqual(["local"]);
    expect(versionBackends(version)).toEqual(version.storage_backends);
  });
  it("excludes the default provider from individual sync choices", () => {
    for (const backend of all) {
      const policies = availableSyncPolicies(backend, all).map(
        (item) => item.value
      );
      expect(policies).not.toContain(storageSource(backend));
      expect(policies).toEqual(expect.arrayContaining(["all", "cloud", "off"]));
    }
    expect(
      availableSyncPolicies("local", ["local"]).map((item) => item.value)
    ).not.toContain("github");
    expect(
      availableSyncPolicies("local", ["local"]).map((item) => item.value)
    ).not.toContain("cnb");
  });
  it("shows every stored location once without private paths or credentials", () => {
    const html = renderToStaticMarkup(<StorageLocations version={version} />);
    expect(html).toContain("此发布的存储位置");
    for (const label of Object.values(storageLabels))
      expect(html).toContain(label);
    expect(html.match(/class="tag"/g)).toHaveLength(6);
    expect(html).not.toContain("关于这份档案");
  });
  it("surfaces partial auto-sync failure without implying publication failed", () => {
    const html = renderToStaticMarkup(
      <StorageLocations
        version={{ ...version, sync_failures: ["cnb_release"] }}
      />
    );
    expect(html).toContain("主文件已发布");
    expect(html).toContain("可稍后手动重试");
  });
});

describe("CNB API safety", () => {
  it("uses the authenticated same-origin sync route and CSRF protection", async () => {
    const fetch = vi.fn().mockResolvedValue(response(version));
    vi.stubGlobal("fetch", fetch);
    setCsrfToken("csrf-only-in-memory");
    await api.syncVersion("project", "version", "cnb_release");
    expect(fetch.mock.calls[0][0]).toBe(
      "/api/v1/projects/project/versions/version/sync"
    );
    const options = fetch.mock.calls[0][1];
    expect(options.headers.get("X-CSRF-Token")).toBe("csrf-only-in-memory");
    expect(JSON.parse(options.body)).toEqual({ backend: "cnb_release" });
    expect(options.credentials).toBe("same-origin");
    expect(options.redirect).toBe("error");
    expect(api.downloadUrl("project", "version")).toBe(
      "/api/v1/projects/project/versions/version/download"
    );
  });
  it("preserves a saved PAT by omitting an untouched secret and configured flags", async () => {
    const config = {
      auth_mode: "pat" as const,
      repo: "org/private",
      branch: "main",
      token_configured: true,
    };
    const fetch = vi.fn().mockImplementation(async () => response(config));
    vi.stubGlobal("fetch", fetch);
    await api.saveCnb(config);
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      auth_mode: "pat",
      repo: "org/private",
      branch: "main",
    });
    await api.saveCnb({ ...config, token: "explicitly-replaced" });
    expect(JSON.parse(fetch.mock.calls[1][1].body).token).toBe(
      "explicitly-replaced"
    );
  });
  it("fails closed on incompatible credential state", async () => {
    for (const bad of [
      {},
      {
        auth_mode: "app",
        repo: "org/private",
        branch: "main",
        token_configured: true,
      },
      { auth_mode: "pat", repo: "org/private", branch: "main" },
    ]) {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response(bad)));
      await expect(api.cnb()).rejects.toThrow("CNB");
    }
  });
  it("validates adaptive storage options before rendering writable selectors", async () => {
    for (const value of [
      null,
      {},
      { backends: ["cnb_repo"], default_storage: "cnb_repo" },
      { backends: ["local", "untrusted"], default_storage: "local" },
      { backends: ["local"], default_storage: "cnb_repo" },
    ]) {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response(value)));
      await expect(api.storageOptions()).rejects.toThrow("存储");
    }
    const valid = {
      backends: ["local", "cnb_repo", "cnb_release"],
      default_storage: "cnb_release",
    };
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response(valid)));
    expect(await api.storageOptions()).toEqual(valid);
  });
});
