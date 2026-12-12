import { describe, expect, it } from "vitest";
import { ApiError } from "./api";
import { isUploadConflict } from "./components/ConflictNotice";
import { renderToStaticMarkup } from "react-dom/server";
import { CompatibilityFields } from "./components/CompatibilityFields";
import {
  aggregateCompatibility,
  appendCompatibility,
  compatibilityFeedback,
  compatibilityFromMetadata,
  matchesCompatibility,
  parseCompatibilityList,
} from "./compatibility";
import type { Metadata } from "./types";

const metadata = (overrides: Partial<Metadata> = {}): Metadata => ({
  type: "mod",
  name: "Example",
  summary: "",
  version: "2.0.0",
  mod_id: "example",
  loaders: [],
  mc_versions: [],
  dependencies: {},
  environment: "",
  license: "",
  authors: [],
  icon: "",
  sha1: "",
  sha512: "",
  size: 1,
  warnings: [],
  ...overrides,
});

describe("Minecraft compatibility", () => {
  it("keeps Maven comma ranges and comparator expressions intact", () => {
    expect(
      parseCompatibilityList(
        "1.21.1, [1.20,1.22)\n(1.18,1.20], >=1.20 <1.22；1.21.1"
      )
    ).toEqual(["1.21.1", "[1.20,1.22)", "(1.18,1.20]", ">=1.20 <1.22"]);
  });
  it("serializes compatibility JSON arrays, including explicit unknown/cleared arrays", () => {
    const form = new FormData();
    appendCompatibility(form, {
      mc_versions: ["[1.20,1.22)"],
      loaders: ["forge"],
    });
    expect(JSON.parse(String(form.get("mc_versions")))).toEqual([
      "[1.20,1.22)",
    ]);
    appendCompatibility(form, { mc_versions: [], loaders: [] });
    expect(form.get("mc_versions")).toBe("[]");
    expect(form.get("loaders")).toBe("[]");
  });
  it("never mistakes the release number or pack format for a game version", () => {
    expect(
      compatibilityFromMetadata(
        metadata({ version: "2.0.0", dependencies: { pack_format: "34" } })
      ).mc_versions
    ).toEqual([]);
    expect(compatibilityFeedback(metadata())).toContain("手动添加");
    expect(
      compatibilityFeedback(
        metadata({ loaders: ["paper"], mc_versions: ["1.21"] })
      )
    ).toContain("不等于精确");
  });
  it("does not expand declared ranges or imply unknown means universal support", () => {
    expect(
      compatibilityFromMetadata(metadata({ mc_versions: [">=1.20 <1.22"] }))
        .mc_versions
    ).toEqual([">=1.20 <1.22"]);
    const html = renderToStaticMarkup(
      <CompatibilityFields
        value={{ gameVersions: "", loaders: "" }}
        onChange={() => undefined}
      />
    );
    expect(html).toContain("Minecraft 支持的游戏版本");
    expect(html).toContain("与发布版本号");
    expect(html).toContain("而非支持所有版本");
    expect(html).toContain("尚未声明游戏兼容性");
  });
  it("distinguishes project declarations from the compatibility of each release", () => {
    const html = renderToStaticMarkup(
      <CompatibilityFields
        scope="project"
        value={{ gameVersions: "1.21.1", loaders: "fabric" }}
        onChange={() => undefined}
      />
    );
    expect(html).toContain("不代表每个发布版本都兼容");
    expect(html).toContain("Minecraft 1.21.1");
  });
  it("shows iteration guidance only for actual HTTP conflict responses", () => {
    expect(isUploadConflict(new ApiError("duplicate", 409))).toBe(true);
    expect(isUploadConflict(new ApiError("invalid", 400))).toBe(false);
    expect(isUploadConflict(new Error("duplicate"))).toBe(false);
  });
  it("aggregates distinct declarations for display and supports literal compatibility filtering", () => {
    const all = aggregateCompatibility([
      { mc_versions: ["1.21.1"], loaders: ["fabric"] },
      { mc_versions: ["1.21.1", "[1.20,1.22)"], loaders: ["forge"] },
    ]);
    expect(all.mc_versions).toEqual(["1.21.1", "[1.20,1.22)"]);
    expect(matchesCompatibility(all, "FABRIC")).toBe(true);
    expect(matchesCompatibility(all, "1.19")).toBe(false);
    expect(matchesCompatibility({}, "")).toBe(true);
  });
});
