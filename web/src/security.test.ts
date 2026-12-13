import { describe, expect, it } from "vitest";
import {
  passwordError,
  selectedActions,
  selectedProjects,
  tokenActions,
} from "./security";

describe("confirmed security contracts", () => {
  it.each([
    ["empty", "", false],
    ["ASCII below minimum", "x".repeat(11), false],
    ["ASCII at minimum", "x".repeat(12), true],
    ["ASCII below maximum", "x".repeat(71), true],
    ["ASCII at maximum", "x".repeat(72), true],
    ["ASCII above maximum", "x".repeat(73), false],
    ["CJK below minimum", "\u6c49".repeat(3) + "xx", false],
    ["CJK at minimum", "\u6c49".repeat(4), true],
    ["CJK below maximum", "\u6c49".repeat(23) + "xx", true],
    ["CJK at maximum", "\u6c49".repeat(24), true],
    ["CJK above maximum", "\u6c49".repeat(24) + "x", false],
    ["emoji below minimum", "\u{1f33f}".repeat(2) + "xxx", false],
    ["emoji at minimum", "\u{1f33f}".repeat(3), true],
    ["emoji below maximum", "\u{1f33f}".repeat(17) + "xxx", true],
    ["emoji at maximum", "\u{1f33f}".repeat(18), true],
    ["emoji above maximum", "\u{1f33f}".repeat(18) + "x", false],
    ["leading and trailing spaces are preserved", " 1234567890 ", true],
  ])("validates UTF-8 bytes: %s", (_label, password, valid) => {
    expect(passwordError(password) === null).toBe(valid);
  });

  it("reports the byte-length error without trailing punctuation", () => {
    expect(passwordError("short")).toBe("密码长度需在 12 到 72 字节之间");
  });

  it("offers only actions that an API token can receive", () => {
    expect(tokenActions.map(([value]) => value)).toEqual([
      "projects:read",
      "projects:write",
      "projects:delete",
      "versions:read",
      "versions:write",
      "versions:delete",
      "download",
      "links:read",
      "links:write",
    ]);
    const form = new FormData();
    for (const action of ["tokens:manage", "settings:manage", "audit:read"]) {
      form.append("actions", action);
    }
    expect(selectedActions(form)).toEqual([]);
  });

  it("does not grant permissions by default or accept obsolete actions", () => {
    const form = new FormData();
    expect(selectedActions(form)).toEqual([]);
    for (const action of ["upload", "read", "write", "modrinth", "unknown"]) {
      form.append("actions", action);
    }
    expect(selectedActions(form)).toEqual([]);
    form.append("actions", "links:write");
    form.append("actions", "download");
    form.append("actions", "download");
    expect(selectedActions(form)).toEqual(["download", "links:write"]);
  });

  it("preserves every explicitly selected verified permission", () => {
    const form = new FormData();
    for (const [action] of tokenActions) form.append("actions", action);
    expect(selectedActions(form)).toEqual(tokenActions.map(([value]) => value));
  });
});

describe("explicit project authorization", () => {
  it("grants no project access by default", () => {
    expect(selectedProjects(new FormData(), ["project-a"])).toEqual([]);
  });

  it("only emits selected real project IDs without duplicates", () => {
    const form = new FormData();
    form.set("project_scope", "scoped");
    for (const value of ["project-a", "project-a", "*", "unknown"]) {
      form.append("project_ids", value);
    }
    expect(
      selectedProjects(form, ["project-a", "project-b", "project-a", "*"])
    ).toEqual(["project-a"]);
  });

  it("grants all projects only by explicit choice, never mixed with IDs", () => {
    const form = new FormData();
    form.set("project_scope", "all");
    form.append("project_ids", "project-a");
    expect(selectedProjects(form, ["project-a"])).toEqual(["*"]);
  });

  it("allows explicit all-project scope before the first MCP project exists", () => {
    const form = new FormData();
    form.set("project_scope", "all");
    form.append("actions", "projects:write");
    expect(selectedProjects(form, [])).toEqual(["*"]);
    expect(selectedActions(form)).toEqual(["projects:write"]);
    form.set("project_scope", "scoped");
    expect(selectedProjects(form, [])).toEqual([]);
  });

  it("does not infer all-project access from a wildcard checkbox", () => {
    const form = new FormData();
    form.append("project_ids", "*");
    expect(selectedProjects(form, ["*"])).toEqual([]);
  });

  it("fails closed when no project IDs are available", () => {
    const form = new FormData();
    form.set("project_scope", "scoped");
    form.append("project_ids", "project-a");
    expect(selectedProjects(form, [])).toEqual([]);
  });
});
