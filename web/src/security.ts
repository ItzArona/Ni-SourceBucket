export const tokenActions = [
  ["projects:read", "读取项目"],
  ["projects:write", "创建与编辑项目"],
  ["projects:delete", "删除项目"],
  ["versions:read", "读取版本"],
  ["versions:write", "上传与发布版本"],
  ["versions:delete", "删除版本"],
  ["download", "下载文件"],
  ["links:read", "读取分享记录"],
  ["links:write", "创建与撤销链接"],
  ["tokens:manage", "管理 API Token"],
  ["settings:manage", "管理工坊设置"],
  ["audit:read", "读取审计记录"],
] as const;
export type TokenAction = (typeof tokenActions)[number][0];

export function passwordError(password: string): string | null {
  const length = new TextEncoder().encode(password).byteLength;
  return length < 12 || length > 72 ? "密码长度需在 12 到 72 字节之间。" : null;
}

export function selectedActions(form: FormData): TokenAction[] {
  const selected = form.getAll("actions").map(String);
  return tokenActions
    .map(([value]) => value)
    .filter((value) => selected.includes(value));
}

export function selectedProjects(
  form: FormData,
  availableIds: readonly string[]
): string[] {
  if (form.get("project_scope") === "all") return ["*"];
  const selected = new Set(form.getAll("project_ids").map(String));
  return [...new Set(availableIds)].filter(
    (id) => id !== "*" && selected.has(id)
  );
}
