import { afterEach, describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { CredentialRecovery } from "./components/CredentialRecovery";
import { displayNameError, profileApi, safeImageSource } from "./profile";

const profile = { username: "admin", display_name: "Workshop", avatar: "" };
afterEach(() => vi.unstubAllGlobals());

describe("administrator profile and recovery", () => {
  it("validates display names using backend character and UTF-8 byte limits", () => {
    expect(displayNameError("A".repeat(64))).toBeUndefined();
    expect(displayNameError("A".repeat(65))).toContain("64");
    expect(displayNameError("工".repeat(43))).toContain("128");
    expect(displayNameError("bad\nname")).toContain("控制字符");
    expect(displayNameError("")).toBeUndefined();
  });
  it("only displays embedded safe PNG/JPEG media, never remote tracking images", () => {
    expect(safeImageSource("data:image/png;base64,aGVsbG8=")).toBeTruthy();
    expect(
      safeImageSource("https://tracker.example/avatar.png")
    ).toBeUndefined();
    expect(
      safeImageSource("data:image/svg+xml;base64,PHN2Zz4=")
    ).toBeUndefined();
    expect(safeImageSource("javascript:alert(1)")).toBeUndefined();
  });
  it("saves only the display name, not the immutable username", async () => {
    const fetch = vi
      .fn()
      .mockResolvedValue(new Response(JSON.stringify({ data: profile })));
    vi.stubGlobal("fetch", fetch);
    await profileApi.save({ display_name: "Workshop" });
    expect(fetch.mock.calls[0][0]).toBe("/api/v1/auth/profile");
    expect(fetch.mock.calls[0][1].method).toBe("PATCH");
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      display_name: "Workshop",
    });
  });
  it("documents exact startup-only recovery names without a fake recovery API", () => {
    const html = renderToStaticMarkup(<CredentialRecovery />);
    expect(html).toContain("NSB_RESET_ADMIN_PASS");
    expect(html).toContain("NSB_RESET_ADMIN_USER");
    expect(html).toContain("再次重启");
    expect(html).not.toContain("<input");
    expect(html).not.toContain("NSB_INIT_ADMIN");
  });
});
