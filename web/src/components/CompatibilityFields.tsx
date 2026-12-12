import { useId } from "react";
import type { Metadata } from "../types";
import {
  compatibilityFeedback,
  parseCompatibilityList,
} from "../compatibility";
import "../compatibility.css";

export interface CompatibilityDraft {
  gameVersions: string;
  loaders: string;
}

export function CompatibilityFields({
  value,
  onChange,
  scope = "release",
  metadata,
  disabled = false,
}: {
  value: CompatibilityDraft;
  onChange: (next: CompatibilityDraft) => void;
  scope?: "project" | "release";
  metadata?: Pick<Metadata, "mc_versions" | "loaders" | "warnings"> | null;
  disabled?: boolean;
}) {
  const id = useId();
  const versions = parseCompatibilityList(value.gameVersions);
  return (
    <fieldset className="compatibility-fields" disabled={disabled}>
      <legend>Minecraft 支持的游戏版本</legend>
      <p className="compatibility-intro">
        {scope === "project"
          ? "项目声明的支持范围；不代表每个发布版本都兼容。每次发布仍需单独核对。"
          : "仅适用于这次发布的文件，与发布版本号（例如 v2.0.0）不同。"}
      </p>
      <div className="field">
        <label htmlFor={`${id}-versions`}>适用 Minecraft 游戏版本 / 范围</label>
        <textarea
          id={`${id}-versions`}
          name="game_versions_input"
          value={value.gameVersions}
          onChange={(event) =>
            onChange({ ...value, gameVersions: event.target.value })
          }
          placeholder={"1.21.1\n1.20.6\n>=1.20 <1.22"}
          rows={3}
          aria-describedby={`${id}-hint`}
        />
        <small id={`${id}-hint`}>
          手动添加、修改或删除；每行一项，也可用逗号分隔。Forge 范围如
          [1.20,1.22) 会完整保留。留空表示尚未声明，而非支持所有版本。
        </small>
      </div>
      <div className="compatibility-preview" aria-live="polite">
        {versions.length ? (
          versions.map((version) => (
            <span className="tag copyable" key={version}>
              Minecraft {version}
            </span>
          ))
        ) : (
          <span className="compatibility-unknown">
            尚未声明游戏兼容性 · 请手动确认
          </span>
        )}
      </div>
      <div className="field">
        <label htmlFor={`${id}-loaders`}>加载器 / 服务端平台</label>
        <input
          id={`${id}-loaders`}
          name="loaders_input"
          value={value.loaders}
          onChange={(event) =>
            onChange({ ...value, loaders: event.target.value })
          }
          placeholder="fabric, forge, neoforge, quilt, paper…"
        />
        <small>
          按真实文件填写；数据包、资源包与光影可留空。插件 API
          声明不等于精确游戏版本兼容性。
        </small>
      </div>
      <p className="compatibility-feedback" role="status">
        {compatibilityFeedback(metadata)}
      </p>
      {metadata?.warnings?.map((warning, index) => (
        <p
          className="compatibility-warning copyable"
          key={`${index}-${warning}`}
        >
          {warning}
        </p>
      ))}
    </fieldset>
  );
}
