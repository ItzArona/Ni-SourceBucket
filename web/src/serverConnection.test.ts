import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { clearCredentials, setCsrfToken } from "./api";
import {
  CONNECTION_POLL_INTERVAL,
  CONNECTION_TIMEOUT,
  probeServerHealth,
  watchServerConnection,
  type ServerConnectionState,
} from "./serverConnection";

const subscriptions: (() => void)[] = [];

function healthResponse(
  payload: unknown = { data: { ok: true } },
  status = 200
) {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json; charset=utf-8" },
  });
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((complete) => {
    resolve = complete;
  });
  return { promise, resolve };
}

function browser(
  online = true,
  visibilityState: DocumentVisibilityState = "visible"
) {
  const window = new EventTarget();
  const document = Object.assign(new EventTarget(), { visibilityState });
  const navigator = { onLine: online };
  vi.stubGlobal("window", window);
  vi.stubGlobal("document", document);
  vi.stubGlobal("navigator", navigator);
  return { window, document, navigator };
}

function watch() {
  const changes = vi.fn<(state: ServerConnectionState) => void>();
  const stop = watchServerConnection(changes);
  subscriptions.push(stop);
  return { changes, stop };
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => {
  subscriptions.splice(0).forEach((stop) => stop());
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  clearCredentials();
});

describe("server health boundary", () => {
  it("uses the public health envelope with same-origin proxy cookies but no API credentials", async () => {
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockResolvedValue(healthResponse());
    vi.stubGlobal("fetch", fetch);
    setCsrfToken("must-not-be-sent");
    const controller = new AbortController();

    expect(await probeServerHealth(controller.signal)).toBe(true);
    const [url, options] = fetch.mock.calls[0];
    expect(url).toBe("/healthz");
    expect(options).toMatchObject({
      method: "GET",
      mode: "same-origin",
      credentials: "same-origin",
      cache: "no-store",
      redirect: "error",
      signal: controller.signal,
    });
    expect([...new Headers(options?.headers)]).toEqual([
      ["accept", "application/json"],
    ]);
    expect(options?.body).toBeUndefined();
  });

  it.each([
    [
      "a proxy HTML page",
      () =>
        new Response("<html>login</html>", {
          headers: { "Content-Type": "text/html" },
        }),
    ],
    [
      "invalid JSON",
      () =>
        new Response("not json", {
          headers: { "Content-Type": "application/json" },
        }),
    ],
    [
      "JSON with an HTML media type",
      () =>
        new Response(JSON.stringify({ data: { ok: true } }), {
          headers: { "Content-Type": "text/html" },
        }),
    ],
    ["an unenveloped response", () => healthResponse({ ok: true })],
    ["a missing data field", () => healthResponse({})],
    ["null", () => healthResponse(null)],
    ["null data", () => healthResponse({ data: null })],
    ["an unhealthy response", () => healthResponse({ data: { ok: false } })],
    ["a truthy non-boolean", () => healthResponse({ data: { ok: "true" } })],
    [
      "an error envelope",
      () => healthResponse({ data: { ok: true }, error: "denied" }),
    ],
    [
      "an authentication failure",
      () => healthResponse({ data: { ok: true } }, 401),
    ],
    ["a server error", () => healthResponse({ data: { ok: true } }, 503)],
    ["no content", () => new Response(null, { status: 204 })],
    [
      "a redirected response",
      () =>
        Object.defineProperty(healthResponse(), "redirected", { value: true }),
    ],
  ] as const)("never reports connected for %s", async (_name, response) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response()));
    expect(await probeServerHealth(new AbortController().signal)).toBe(false);
  });

  it("treats rejected fetch and aborted probes as offline without logging response details", async () => {
    const log = vi.spyOn(console, "error");
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockRejectedValueOnce(new TypeError("network unavailable"))
      .mockResolvedValueOnce(healthResponse());
    vi.stubGlobal("fetch", fetch);
    expect(await probeServerHealth(new AbortController().signal)).toBe(false);
    const aborted = new AbortController();
    aborted.abort();
    expect(await probeServerHealth(aborted.signal)).toBe(false);
    expect(log).not.toHaveBeenCalled();
  });
});

describe("server connection lifecycle", () => {
  it("starts offline until a real server response succeeds, regardless of browser connectivity", async () => {
    browser();
    const pending = deferred<Response>();
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockReturnValue(pending.promise);
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();

    expect(changes.mock.calls).toEqual([["offline"]]);
    expect(fetch).toHaveBeenCalledTimes(1);
    pending.resolve(healthResponse());
    await vi.advanceTimersByTimeAsync(0);
    expect(changes.mock.calls).toEqual([["offline"], ["connected"]]);
  });

  it("releases unread proxy response bodies without waiting for the deadline", async () => {
    browser();
    const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValue(
      new Response("<html>proxy error</html>", {
        headers: { "Content-Type": "text/html" },
      })
    );
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();
    await vi.advanceTimersByTimeAsync(0);
    expect(changes.mock.calls).toEqual([["offline"]]);
    expect(fetch.mock.calls[0][1]?.signal?.aborted).toBe(true);
    expect(vi.getTimerCount()).toBe(1);
  });

  it("detects a stopped server while the browser stays online, then recovers by polling", async () => {
    browser();
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockResolvedValueOnce(healthResponse())
      .mockRejectedValueOnce(new TypeError("connection refused"))
      .mockResolvedValueOnce(healthResponse());
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();
    await vi.advanceTimersByTimeAsync(0);
    expect(changes).toHaveBeenLastCalledWith("connected");

    await vi.advanceTimersByTimeAsync(CONNECTION_POLL_INTERVAL);
    expect(changes).toHaveBeenLastCalledWith("offline");
    await vi.advanceTimersByTimeAsync(CONNECTION_POLL_INTERVAL);
    expect(changes.mock.calls).toEqual([
      ["offline"],
      ["connected"],
      ["offline"],
      ["connected"],
    ]);
    expect(fetch).toHaveBeenCalledTimes(3);
  });

  it("does not probe while initially offline, and online events only initiate verification", async () => {
    const env = browser(false);
    const pending = deferred<Response>();
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockReturnValue(pending.promise);
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();
    expect(fetch).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);

    env.navigator.onLine = true;
    env.window.dispatchEvent(new Event("online"));
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(changes.mock.calls).toEqual([["offline"]]);
    pending.resolve(healthResponse());
    await vi.advanceTimersByTimeAsync(0);
    expect(changes).toHaveBeenLastCalledWith("connected");
  });

  it("immediately marks a disconnect and ignores a late pre-disconnect success", async () => {
    const env = browser();
    const pending = deferred<Response>();
    const restored = deferred<Response>();
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockResolvedValueOnce(healthResponse())
      .mockReturnValueOnce(pending.promise)
      .mockReturnValueOnce(restored.promise);
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();
    await vi.advanceTimersByTimeAsync(0);
    await vi.advanceTimersByTimeAsync(CONNECTION_POLL_INTERVAL);
    const oldSignal = fetch.mock.calls[1][1]?.signal;

    env.navigator.onLine = false;
    env.window.dispatchEvent(new Event("offline"));
    expect(oldSignal?.aborted).toBe(true);
    expect(changes).toHaveBeenLastCalledWith("offline");
    expect(vi.getTimerCount()).toBe(0);
    env.navigator.onLine = true;
    env.window.dispatchEvent(new Event("online"));
    pending.resolve(healthResponse());
    await vi.advanceTimersByTimeAsync(0);
    expect(changes).toHaveBeenLastCalledWith("offline");
    restored.resolve(healthResponse());
    await vi.advanceTimersByTimeAsync(0);
    expect(changes).toHaveBeenLastCalledWith("connected");
  });

  it("bounds an unresponsive request, aborts it, and can retry even if fetch ignores abort", async () => {
    browser();
    const stalled = deferred<Response>();
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockResolvedValueOnce(healthResponse())
      .mockReturnValueOnce(stalled.promise)
      .mockResolvedValueOnce(healthResponse());
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();
    await vi.advanceTimersByTimeAsync(0);
    await vi.advanceTimersByTimeAsync(CONNECTION_POLL_INTERVAL);
    const stalledSignal = fetch.mock.calls[1][1]?.signal;
    await vi.advanceTimersByTimeAsync(CONNECTION_TIMEOUT - 1);
    expect(changes).toHaveBeenLastCalledWith("connected");
    await vi.advanceTimersByTimeAsync(1);
    expect(stalledSignal?.aborted).toBe(true);
    expect(changes).toHaveBeenLastCalledWith("offline");
    await vi.advanceTimersByTimeAsync(CONNECTION_POLL_INTERVAL);
    expect(changes).toHaveBeenLastCalledWith("connected");
    stalled.resolve(healthResponse({ data: { ok: false } }));
    await vi.advanceTimersByTimeAsync(0);
    expect(changes).toHaveBeenLastCalledWith("connected");
    expect(fetch).toHaveBeenCalledTimes(3);
  });

  it("includes stalled response-body parsing in the deadline", async () => {
    browser();
    const stalledBody = deferred<unknown>();
    const response = healthResponse();
    vi.spyOn(response, "json").mockReturnValue(stalledBody.promise);
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockResolvedValueOnce(healthResponse())
      .mockResolvedValueOnce(response);
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();
    await vi.advanceTimersByTimeAsync(0);
    await vi.advanceTimersByTimeAsync(
      CONNECTION_POLL_INTERVAL + CONNECTION_TIMEOUT
    );
    expect(changes).toHaveBeenLastCalledWith("offline");
    expect(fetch.mock.calls[1][1]?.signal?.aborted).toBe(true);
    stalledBody.resolve({ data: { ok: true } });
    await vi.advanceTimersByTimeAsync(0);
    expect(changes).toHaveBeenLastCalledWith("offline");
  });

  it("pauses in the background and rechecks on foreground without trusting stale success", async () => {
    const env = browser();
    const foreground = deferred<Response>();
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockResolvedValueOnce(healthResponse())
      .mockReturnValueOnce(foreground.promise);
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();
    await vi.advanceTimersByTimeAsync(0);

    env.document.visibilityState = "hidden";
    env.document.dispatchEvent(new Event("visibilitychange"));
    expect(changes).toHaveBeenLastCalledWith("offline");
    expect(vi.getTimerCount()).toBe(0);
    await vi.advanceTimersByTimeAsync(CONNECTION_POLL_INTERVAL * 4);
    expect(fetch).toHaveBeenCalledTimes(1);
    env.document.visibilityState = "visible";
    env.document.dispatchEvent(new Event("visibilitychange"));
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(changes).toHaveBeenLastCalledWith("offline");
    foreground.resolve(healthResponse());
    await vi.advanceTimersByTimeAsync(0);
    expect(changes).toHaveBeenLastCalledWith("connected");
  });

  it("waits for visibility when initially hidden and coalesces foreground/focus/online probes", async () => {
    const env = browser(true, "hidden");
    const pending = deferred<Response>();
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockReturnValue(pending.promise);
    vi.stubGlobal("fetch", fetch);
    watch();
    expect(fetch).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);

    env.document.visibilityState = "visible";
    env.document.dispatchEvent(new Event("visibilitychange"));
    env.window.dispatchEvent(new Event("focus"));
    env.window.dispatchEvent(new Event("online"));
    await vi.advanceTimersByTimeAsync(CONNECTION_TIMEOUT - 1);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("uses focus to recheck a server that went away without any offline event", async () => {
    const env = browser();
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockResolvedValueOnce(healthResponse())
      .mockResolvedValueOnce(healthResponse({ data: { ok: false } }, 503));
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();
    await vi.advanceTimersByTimeAsync(0);
    env.window.dispatchEvent(new Event("focus"));
    await vi.advanceTimersByTimeAsync(0);
    expect(changes).toHaveBeenLastCalledWith("offline");
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("deduplicates unchanged statuses instead of announcing each successful poll", async () => {
    browser();
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockImplementation(async () => healthResponse());
    vi.stubGlobal("fetch", fetch);
    const { changes } = watch();
    await vi.advanceTimersByTimeAsync(CONNECTION_POLL_INTERVAL * 3);
    expect(fetch).toHaveBeenCalledTimes(4);
    expect(changes.mock.calls).toEqual([["offline"], ["connected"]]);
  });

  it("cleans up every timer/listener and rejects late responses across a strict-mode remount", async () => {
    const env = browser();
    const pending = deferred<Response>();
    const addWindow = vi.spyOn(env.window, "addEventListener");
    const removeWindow = vi.spyOn(env.window, "removeEventListener");
    const addDocument = vi.spyOn(env.document, "addEventListener");
    const removeDocument = vi.spyOn(env.document, "removeEventListener");
    const fetch = vi
      .fn<typeof globalThis.fetch>()
      .mockReturnValueOnce(pending.promise)
      .mockResolvedValueOnce(healthResponse());
    vi.stubGlobal("fetch", fetch);
    const first = watch();
    const firstSignal = fetch.mock.calls[0][1]?.signal;
    first.stop();
    expect(firstSignal?.aborted).toBe(true);
    expect(vi.getTimerCount()).toBe(0);
    expect(removeWindow.mock.calls).toEqual(addWindow.mock.calls);
    expect(removeDocument.mock.calls).toEqual(addDocument.mock.calls);

    const second = watch();
    pending.resolve(healthResponse());
    await vi.advanceTimersByTimeAsync(0);
    expect(first.changes.mock.calls).toEqual([["offline"]]);
    expect(second.changes.mock.calls).toEqual([["offline"], ["connected"]]);
    second.stop();
    expect(vi.getTimerCount()).toBe(0);
    env.window.dispatchEvent(new Event("online"));
    env.window.dispatchEvent(new Event("offline"));
    env.window.dispatchEvent(new Event("focus"));
    env.document.dispatchEvent(new Event("visibilitychange"));
    await vi.advanceTimersByTimeAsync(CONNECTION_POLL_INTERVAL * 2);
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(second.changes.mock.calls).toEqual([["offline"], ["connected"]]);
  });
});
