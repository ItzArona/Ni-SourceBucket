import { ApiError } from "../api";

export function isUploadConflict(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409;
}

export function ConflictNotice({ error }: { error: unknown }) {
  if (!isUploadConflict(error)) return null;
  return (
    <div className="conflict-recovery" role="status">
      <strong>同一项目中的发布版本号或文件名已存在</strong>
      <p>请迭代发布版本号，并重新命名产物文件后重试；仅修改发布版本号不能解决同名文件冲突。</p>
      <p>已保留选中的文件和表单内容，可直接在下方修改后再次提交。多个发布版本可以支持同一个 Minecraft 游戏版本，不需要为此改变游戏兼容范围。</p>
    </div>
  );
}
