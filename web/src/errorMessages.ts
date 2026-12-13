const storageWriteErrors: Record<string, string> = {
  "storage upload failed": "文件上传失败，请检查所选存储的连接和写入权限",
  "storage synchronization failed":
    "文件同步失败，请检查目标存储的连接和写入权限",
  "storage download failed": "无法读取源文件，请检查源存储的连接和读取权限",
  "storage integrity check failed": "源文件完整性校验失败，已停止同步",
  "github repository validation failed":
    "GitHub 仓库验证失败，请检查连接凭据、私有仓库名称和写入权限",
  "github branch validation failed":
    "无法读取 GitHub 目标分支，请确认分支名正确、已有至少一次提交且允许读取仓库内容",
  "github release creation failed":
    "GitHub 创建 Release 失败，请检查 Contents 写入权限和仓库的标签创建规则",
  "github asset upload failed":
    "GitHub 附件上传失败，请检查服务器到 uploads.github.com 的连接、文件大小和写入权限",
  "github asset verification failed":
    "无法确认 GitHub 附件的上传状态或大小，未记录该副本。请先核对 Release 中的附件",
  "cnb repository validation failed":
    "CNB 仓库验证失败，请检查个人令牌和私有仓库的写入权限",
  "cnb release creation failed":
    "CNB 创建 Release 失败，请检查目标分支是否已初始化，以及令牌是否有 repo-release:rw 权限",
  "cnb upload url request failed":
    "无法获取有效的 CNB 附件上传与确认地址，请检查 Release 写入权限后重试",
  "cnb asset upload failed":
    "CNB 附件上传失败，请检查存储配额和服务器网络后重试",
  "cnb asset confirmation failed":
    "CNB 未能确认附件，请检查 Release 写入权限后重试",
  "cnb asset verification failed":
    "无法从 CNB 读回并核对附件，请检查 Release 读取权限后重试",
};

// A gateway may replace the response after a write has started.
export function storageWriteError(raw: string): string {
  const key = raw.trim().toLowerCase();
  return Object.hasOwn(storageWriteErrors, key)
    ? storageWriteErrors[key]
    : "请求失败（HTTP 502），无法确认存储结果。请先刷新版本列表，核对文件的存储位置后再决定是否重试";
}

const translations: Record<string, string> = {
  ...storageWriteErrors,
  "cnb credentials or private repository validation failed":
    storageWriteErrors["cnb repository validation failed"],
  "invalid credentials": "身份信息无效",
  unauthorized: "身份信息无效",
  "authentication required": "需要身份验证",
  forbidden: "没有访问权限",
  "permission denied": "没有访问权限",
  "invalid origin": "请求来源无效",
  "csrf validation failed": "安全校验失败",
  "rate limit exceeded": "请求过于频繁",
  "rate limited": "请求过于频繁",
  "too many requests": "请求过于频繁",
  "security unavailable": "认证服务不可用",
  "invalid request": "请求参数无效",
  "invalid input": "输入无效",
  "invalid username": "用户名无效",
  "invalid json body": "请求格式无效",
  "request body too large": "请求内容过大",
  "internal server error": "服务器内部错误",
  "service unavailable": "服务暂不可用",
  "request canceled": "请求已取消",
  "request cancelled": "请求已取消",
  "resource conflict": "资源冲突",
  "not found": "资源不存在",
};

export function errorMessage(raw: string, status?: number): string {
  const message = raw.trim().replace(/[。.!！]+$/u, "");
  const key = message.toLowerCase();
  if (Object.hasOwn(translations, key)) return translations[key];
  // Do not turn an unknown server error into an authentication failure.
  if (message) return message;
  switch (status) {
    case 401:
      return "身份信息无效";
    case 403:
      return "没有访问权限";
    case 429:
      return "请求过于频繁";
    case 503:
      return "服务暂不可用";
    case undefined:
      return "操作未完成";
    default:
      return `请求失败（HTTP ${status}）`;
  }
}
