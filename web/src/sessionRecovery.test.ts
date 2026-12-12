import { afterEach, describe, expect, it, vi } from "vitest";
import { api, clearCredentials, request, setCsrfToken } from "./api";
import { logoutSession } from "./sessionRecovery";

function response(payload: unknown, status = 200) {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

afterEach(() => {
  clearCredentials();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("explicit session logout recovery", () => {
  it.each([200, 204, 401])(
    "clears credentials and refreshes once after logout HTTP %i",
    async (status) => {
      const fetch = vi.fn<typeof globalThis.fetch>()
        .mockResolvedValueOnce(status === 204 ? new Response(null, { status }) : response(status === 401 ? { error: "invalid credentials" } : { data: { ok: true } }, status))
        .mockResolvedValueOnce(response({ data: {} }));
      vi.stubGlobal("fetch", fetch);
      setCsrfToken("expired-session-csrf");
      const refresh = vi.fn();

      await expect(logoutSession(refresh)).resolves.toBeUndefined();
      expect(refresh).toHaveBeenCalledTimes(1);
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(fetch.mock.calls[0][0]).toBe("/api/v1/auth/logout");
      expect(fetch.mock.calls[0][1]?.method).toBe("POST");
      expect(new Headers(fetch.mock.calls[0][1]?.headers).get("X-CSRF-Token")).toBe("expired-session-csrf");
      await request("/projects", { method: "POST", body: "{}" });
      expect(new Headers(fetch.mock.calls[1][1]?.headers).has("X-CSRF-Token")).toBe(false);
    }
  );

  it("lets the existing session refresh recognize a revoked cookie as unauthenticated", async () => {
    const fetch = vi.fn<typeof globalThis.fetch>()
      .mockResolvedValueOnce(response({ error: "invalid credentials" }, 401))
      .mockResolvedValueOnce(response({ data: { initialized: true } }))
      .mockResolvedValueOnce(response({ error: "invalid credentials" }, 401));
    vi.stubGlobal("fetch", fetch);
    let refreshed: ReturnType<typeof api.status> | undefined;
    const refresh = vi.fn(() => {
      refreshed = api.status();
    });

    await logoutSession(refresh);
    expect(await refreshed).toEqual({ initialized: true, authenticated: false });
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(fetch.mock.calls.map(([url]) => url)).toEqual([
      "/api/v1/auth/logout",
      "/api/v1/bootstrap/status",
      "/api/v1/auth/me",
    ]);
  });

  it.each([403, 429, 500, 503])(
    "keeps the real HTTP %i error and session credentials instead of pretending logout succeeded",
    async (status) => {
      const fetch = vi.fn<typeof globalThis.fetch>()
        .mockResolvedValueOnce(response({ error: "request rejected" }, status))
        .mockResolvedValueOnce(response({ data: {} }));
      vi.stubGlobal("fetch", fetch);
      setCsrfToken("still-valid-session-csrf");
      const refresh = vi.fn();

      await expect(logoutSession(refresh)).rejects.toMatchObject({ status });
      expect(refresh).not.toHaveBeenCalled();
      expect(fetch).toHaveBeenCalledTimes(1);
      await request("/projects", { method: "POST", body: "{}" });
      expect(new Headers(fetch.mock.calls[1][1]?.headers).get("X-CSRF-Token")).toBe("still-valid-session-csrf");
    }
  );

  it("preserves network failures for the existing error UI without refreshing", async () => {
    const fetch = vi.fn<typeof globalThis.fetch>()
      .mockRejectedValueOnce(new TypeError("network unavailable"))
      .mockResolvedValueOnce(response({ data: {} }));
    vi.stubGlobal("fetch", fetch);
    setCsrfToken("still-valid-session-csrf");
    const refresh = vi.fn();

    await expect(logoutSession(refresh)).rejects.toMatchObject({ status: 0 });
    expect(refresh).not.toHaveBeenCalled();
    await request("/projects", { method: "POST", body: "{}" });
    expect(new Headers(fetch.mock.calls[1][1]?.headers).get("X-CSRF-Token")).toBe("still-valid-session-csrf");
  });

  it("propagates cancellation and unexpected errors unchanged", async () => {
    const refresh = vi.fn();
    const abort = new DOMException("canceled", "AbortError");
    const unexpected = new Error("unexpected failure");
    const logout = vi.spyOn(api, "logout")
      .mockRejectedValueOnce(abort)
      .mockRejectedValueOnce(unexpected);

    await expect(logoutSession(refresh)).rejects.toBe(abort);
    await expect(logoutSession(refresh)).rejects.toBe(unexpected);
    expect(refresh).not.toHaveBeenCalled();
    expect(logout).toHaveBeenCalledTimes(2);
  });

  it("does not swallow failed-login or protected-request 401s or trigger a hidden refresh", async () => {
    const fetch = vi.fn<typeof globalThis.fetch>()
      .mockImplementation(async () => response({ error: "invalid credentials" }, 401));
    vi.stubGlobal("fetch", fetch);

    await expect(api.login({ username: "admin", password: "wrong-password" })).rejects.toMatchObject({ status: 401 });
    await expect(api.projects()).rejects.toMatchObject({ status: 401 });
    expect(fetch.mock.calls.map(([url]) => url)).toEqual([
      "/api/v1/auth/login",
      "/api/v1/projects",
    ]);
  });
});
