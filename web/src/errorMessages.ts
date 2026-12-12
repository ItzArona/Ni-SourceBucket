const translations: Record<string, string> = {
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
