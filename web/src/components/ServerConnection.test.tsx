import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { ServerConnection } from "./ServerConnection";

// Server rendering must not run an effect or optimistically claim connectivity.
describe("workspace connection indicator", () => {
  it("renders one conservative status line with no decorative workspace content", () => {
    const fetch = vi.spyOn(globalThis, "fetch");
    try {
      const html = renderToStaticMarkup(<ServerConnection />);
      expect(html).toBe(
        '<div class="workspace-stamp workspace-connection" data-state="offline" role="status" aria-live="polite"><span class="status-dot" aria-hidden="true"></span><span>离线中</span></div>'
      );
      expect(fetch).not.toHaveBeenCalled();
    } finally {
      fetch.mockRestore();
    }
  });
});
