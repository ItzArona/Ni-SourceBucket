import { afterEach, describe, expect, it, vi } from "vitest";
import { inspectArchive } from "./archive";
import { clearCredentials, setCsrfToken } from "./api";

afterEach(() => { vi.unstubAllGlobals(); clearCredentials(); });
const data = { name: "Example", slug: "example", summary: "Description", description: "Description", type: "mod", icon: "", version: "2.0.0", mod_id: "example", loaders: ["forge"], mc_versions: ["[1.20,1.22)"], authors: [], license: "MIT", warnings: ["Verify compatibility"] };
const response = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

describe("archive inspection API", () => {
  it("inspects multipart file without publishing and preserves ranges and warnings", async () => {
    const fetch = vi.fn().mockResolvedValue(response({ data }));
    vi.stubGlobal("fetch", fetch);
    setCsrfToken("csrf");
    const result = await inspectArchive(new File(["archive"], "example.jar"));
    expect(fetch.mock.calls[0][0]).toBe("/api/v1/projects/inspect");
    expect(fetch.mock.calls[0][1].method).toBe("POST");
    expect(fetch.mock.calls[0][1].headers.get("X-CSRF-Token")).toBe("csrf");
    expect(fetch.mock.calls[0][1].headers.has("Content-Type")).toBe(false);
    expect(fetch.mock.calls[0][1].body.get("file").name).toBe("example.jar");
    expect(result.mc_versions).toEqual(["[1.20,1.22)"]);
    expect(result.warnings).toEqual(["Verify compatibility"]);
  });
  it("does not apply incompatible API shapes or hide server errors", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(response({ data: { name: "incomplete" } })).mockResolvedValueOnce(response({ error: "invalid Minecraft archive" }, 400)));
    await expect(inspectArchive(new File(["x"], "x.zip"))).rejects.toThrow("不兼容");
    await expect(inspectArchive(new File(["x"], "x.zip"))).rejects.toThrow("invalid Minecraft archive");
  });
});
