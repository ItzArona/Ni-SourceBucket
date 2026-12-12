import type { Compatibility } from "../compatibility";
import "../compatibility.css";

export function CompatibilitySummary({ value, scope = "release" }: { value: { mc_versions?: Compatibility["mc_versions"] | null; loaders?: Compatibility["loaders"] | null }; scope?: "release" | "aggregate" | "project" }) {
  return (
    <div className="compatibility-summary">
      <small>{scope === "aggregate" ? "已发布版本的 Minecraft 支持汇总（并集），不代表每个版本都兼容" : scope === "project" ? "项目声明的 Minecraft 支持范围，每个发布版本须单独核对" : "此发布版本的 Minecraft 游戏兼容性"}</small>
      <div className="tag-list">
        {value.mc_versions?.length ? value.mc_versions.map((version) => <span className="tag copyable" key={version}>Minecraft {version}</span>) : <span className="compatibility-unknown">尚未声明 Minecraft 游戏版本</span>}
        {value.loaders?.map((loader) => <span className="tag copyable" key={loader}>{loader}</span>)}
      </div>
    </div>
  );
}
