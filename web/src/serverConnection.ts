export type ServerConnectionState = "connected" | "offline";

export const CONNECTION_POLL_INTERVAL = 15_000;
export const CONNECTION_TIMEOUT = 5_000;

export async function probeServerHealth(signal: AbortSignal): Promise<boolean> {
  try {
    // Keep same-origin proxy cookies, but never add API keys or CSRF credentials.
    const response = await fetch("/healthz", {
      method: "GET",
      headers: { Accept: "application/json" },
      credentials: "same-origin",
      mode: "same-origin",
      cache: "no-store",
      redirect: "error",
      signal,
    });
    if (
      response.status !== 200 ||
      response.redirected ||
      response.headers
        .get("Content-Type")
        ?.split(";")[0]
        .trim()
        .toLowerCase() !== "application/json"
    )
      return false;
    const payload: unknown = await response.json();
    if (!payload || typeof payload !== "object" || "error" in payload)
      return false;
    const data = (payload as { data?: unknown }).data;
    return (
      !signal.aborted &&
      !!data &&
      typeof data === "object" &&
      "ok" in data &&
      data.ok === true
    );
  } catch {
    return false;
  }
}

export function watchServerConnection(
  onChange: (state: ServerConnectionState) => void
): () => void {
  let stopped = false;
  let lastState: ServerConnectionState | undefined;
  let active: AbortController | undefined;
  let deadline: ReturnType<typeof setTimeout> | undefined;
  let retry: ReturnType<typeof setTimeout> | undefined;

  function report(state: ServerConnectionState) {
    if (!stopped && state !== lastState) {
      lastState = state;
      onChange(state);
    }
  }
  function canProbe() {
    return navigator.onLine !== false && document.visibilityState !== "hidden";
  }
  function cancelProbe() {
    const controller = active;
    active = undefined;
    clearTimeout(deadline);
    deadline = undefined;
    controller?.abort();
  }
  function clearRetry() {
    clearTimeout(retry);
    retry = undefined;
  }
  function schedule() {
    if (!stopped && canProbe())
      retry = setTimeout(() => {
        retry = undefined;
        check();
      }, CONNECTION_POLL_INTERVAL);
  }
  function check() {
    if (stopped || active) return;
    clearRetry();
    if (!canProbe()) {
      report("offline");
      return;
    }
    const controller = new AbortController();
    active = controller;
    deadline = setTimeout(() => {
      if (stopped || active !== controller) return;
      cancelProbe();
      report("offline");
      schedule();
    }, CONNECTION_TIMEOUT);
    void probeServerHealth(controller.signal).then((healthy) => {
      // Aborted, timed-out or previous-mount responses must never restore status.
      if (stopped || active !== controller) return;
      // Also release an unread body when a proxy returned HTML or an error.
      cancelProbe();
      report(healthy && canProbe() ? "connected" : "offline");
      schedule();
    });
  }
  function pause() {
    clearRetry();
    cancelProbe();
    report("offline");
  }
  function resume() {
    if (!canProbe()) pause();
    else check();
  }

  report("offline");
  window.addEventListener("offline", pause);
  window.addEventListener("online", resume);
  window.addEventListener("focus", resume);
  document.addEventListener("visibilitychange", resume);
  check();

  return () => {
    stopped = true;
    clearRetry();
    cancelProbe();
    window.removeEventListener("offline", pause);
    window.removeEventListener("online", resume);
    window.removeEventListener("focus", resume);
    document.removeEventListener("visibilitychange", resume);
  };
}
