import type { Metadata } from "./types";

export interface Compatibility {
  mc_versions: string[];
  loaders: string[];
}

// Maven intervals contain commas; only split separators outside an interval.
export function parseCompatibilityList(value: string): string[] {
  const result: string[] = [];
  let entry = "";
  let depth = 0;
  const append = () => {
    const trimmed = entry.trim();
    if (trimmed && !result.includes(trimmed)) result.push(trimmed);
    entry = "";
  };
  for (const character of value) {
    if (character === "[" || character === "(") depth += 1;
    if (character === "]" || character === ")") depth = Math.max(0, depth - 1);
    if (
      character === "\n" ||
      character === ";" ||
      character === "；" ||
      ((character === "," || character === "，") && depth === 0)
    )
      append();
    else entry += character;
  }
  append();
  return result;
}

export function compatibilityFromMetadata(metadata: Metadata): Compatibility {
  return {
    mc_versions: [...(metadata.mc_versions ?? [])],
    loaders: [...(metadata.loaders ?? [])],
  };
}

export function compatibilityFeedback(
  metadata?: Pick<Metadata, "mc_versions" | "loaders"> | null
): string {
  if (!metadata)
    return "可手动填写具体游戏版本或兼容范围。游戏版本与作品的发布版本号相互独立。";
  const loaders = metadata.loaders ?? [];
  if (
    loaders.some((loader) =>
      /bukkit|spigot|paper|purpur|sponge|velocity|bungee/i.test(loader)
    )
  ) {
    return "插件的 api-version 仅代表 API 声明，不等于精确 Minecraft 兼容版本。请按实际测试结果手动确认，不自动扩展支持范围。";
  }
  if (!metadata.mc_versions?.length) {
    return "档案未声明可确认的 Minecraft 版本。pack_format、文件名或 API 声明不足以证明兼容性，请手动添加。";
  }
  return "已预填档案声明的游戏版本或范围，尚未验证实际兼容性；请核对后再发布。范围不会被猜测展开成具体版本。";
}

export function aggregateCompatibility(
  items: Array<{ mc_versions?: string[] | null; loaders?: string[] | null }>
): Compatibility {
  return {
    mc_versions: [...new Set(items.flatMap((item) => item.mc_versions ?? []))],
    loaders: [...new Set(items.flatMap((item) => item.loaders ?? []))],
  };
}

export function matchesCompatibility(
  item: { mc_versions?: string[] | null; loaders?: string[] | null },
  query: string
): boolean {
  const needle = query.trim().toLocaleLowerCase();
  return (
    !needle ||
    [...(item.mc_versions ?? []), ...(item.loaders ?? [])].some((value) =>
      value.toLocaleLowerCase().includes(needle)
    )
  );
}

export function appendCompatibility(
  form: FormData,
  compatibility: Compatibility
) {
  form.set("mc_versions", JSON.stringify(compatibility.mc_versions));
  form.set("loaders", JSON.stringify(compatibility.loaders));
}
