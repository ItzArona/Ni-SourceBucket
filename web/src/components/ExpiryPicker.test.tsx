import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ExpiryPicker, expirySeconds, formatTokenExpiry } from "./ExpiryPicker";

describe("API Token expiration", () => {
  it("displays a permanent token without inventing a deadline", () => {
    expect(formatTokenExpiry(0)).toBe("永不过期");
    const html = renderToStaticMarkup(<ExpiryPicker value={0} onClose={() => {}} />);
    expect(html).not.toContain('aria-pressed="true"');
    expect(html).not.toMatch(/datetime-local|<select\b/);
    expect(html).toContain("永不过期");
    expect(html.match(/<button\b/g)?.length).toBeGreaterThan(28);
    expect(html).not.toMatch(/<button\b(?![^>]*type="button")/);
  });

  it("round-trips a local date and time in Unix seconds", () => {
    const seconds = new Date(2032, 1, 29, 8, 3).getTime() / 1000;
    expect(expirySeconds("2032-02-29", "8", "03")).toBe(seconds);
    expect(formatTokenExpiry(seconds)).toBe("2032-02-29 08:03");
  });

  it.each([
    ["2031-02-29", "12", "00"],
    ["2032-02-29", "24", "00"],
    ["2032-02-29", "12", "60"],
    ["2032-02-29", "", "00"],
    ["2032-02-29", "-1", "20"],
    ["", "12", "00"],
  ])("rejects %s %s:%s rather than granting an unlimited lifetime", (day, hour, minute) => {
    expect(expirySeconds(day, hour, minute)).toBeNull();
  });
});
