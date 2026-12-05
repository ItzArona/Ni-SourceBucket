import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, clearCredentials, request, setCsrfToken } from "./api";

afterEach(() => {
  vi.unstubAllGlobals();
  clearCredentials();
});
function response(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}
describe("same-origin API boundary", () => {
  it("uses the v1 envelope and never asks fetch to include cross-origin credentials", async () => {
    const fetch = vi.fn().mockResolvedValue(response({ data: [] }));
    vi.stubGlobal("fetch", fetch);
    expect(await request("/projects")).toEqual([]);
    const [url, options] = fetch.mock.calls[0];
    expect(url).toBe("/api/v1/projects");
    expect(options.credentials).toBe("same-origin");
    expect(options.cache).toBe("no-store");
    expect(options.redirect).toBe("error");
  });
  it("sends CSRF only on mutations and JSON content type only for JSON", async () => {
    const fetch = vi
      .fn()
      .mockImplementation(async () => response({ data: {} }));
    vi.stubGlobal("fetch", fetch);
    setCsrfToken("memory-only-test");
    await request("/projects", { method: "POST", body: "{}" });
    expect(fetch.mock.calls[0][1].headers.get("X-CSRF-Token")).toBe(
      "memory-only-test"
    );
    expect(fetch.mock.calls[0][1].headers.get("Content-Type")).toBe(
      "application/json"
    );
    await request("/projects");
    expect(fetch.mock.calls[1][1].headers.has("X-CSRF-Token")).toBe(false);
  });
  it("preserves multipart boundary generation", async () => {
    const fetch = vi.fn().mockResolvedValue(response({ data: {} }));
    vi.stubGlobal("fetch", fetch);
    const form = new FormData();
    form.append("file", new Blob(["content"]), "resource.zip");
    await request("/projects/p/versions", { method: "POST", body: form });
    expect(fetch.mock.calls[0][1].headers.has("Content-Type")).toBe(false);
  });
  it("exposes actionable backend errors instead of false success", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(response({ error: "权限不足" }, 403))
    );
    await expect(request("/tokens")).rejects.toMatchObject({
      status: 403,
      message: "权限不足",
    });
  });
  it("rejects HTML and invalid envelopes", async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(new Response("<html>proxy error</html>"))
      .mockResolvedValueOnce(response({ wrong: true }));
    vi.stubGlobal("fetch", fetch);
    await expect(request("/projects")).rejects.toBeInstanceOf(ApiError);
    await expect(request("/projects")).rejects.toThrow("data");
  });
  it("handles network failures and no-content deletion", async () => {
    const fetch = vi
      .fn()
      .mockRejectedValueOnce(new TypeError("network"))
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetch);
    await expect(request("/projects")).rejects.toMatchObject({ status: 0 });
    expect(await request("/projects/p", { method: "DELETE" })).toBeUndefined();
  });
  it("rejects external destinations without a network request", async () => {
    const fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);
    await expect(request("//example.com")).rejects.toBeInstanceOf(ApiError);
    expect(fetch).not.toHaveBeenCalled();
  });
});
