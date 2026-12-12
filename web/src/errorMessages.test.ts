import { describe, expect, it } from "vitest";
import { errorMessage } from "./errorMessages";

describe("concise error translation", () => {
  it.each([
    ["invalid credentials", "身份信息无效"],
    [" Invalid Credentials. ", "身份信息无效"],
    ["unauthorized", "身份信息无效"],
    ["authentication required", "需要身份验证"],
    ["forbidden", "没有访问权限"],
    ["permission denied", "没有访问权限"],
    ["invalid origin", "请求来源无效"],
    ["CSRF validation failed", "安全校验失败"],
    ["rate limit exceeded", "请求过于频繁"],
    ["too many requests", "请求过于频繁"],
    ["security unavailable", "认证服务不可用"],
    ["internal server error", "服务器内部错误"],
    ["invalid request", "请求参数无效"],
    ["invalid JSON body", "请求格式无效"],
    ["密码长度需在 12 到 72 字节之间。", "密码长度需在 12 到 72 字节之间"],
  ])(
    "translates %s without a generic heading or punctuation",
    (source, expected) => {
      expect(errorMessage(source)).toBe(expected);
    }
  );

  it.each([
    [401, "身份信息无效"],
    [403, "没有访问权限"],
    [429, "请求过于频繁"],
    [503, "服务暂不可用"],
    [502, "请求失败（HTTP 502）"],
  ])(
    "only uses HTTP %i fallback when the server supplied no message",
    (status, expected) => {
      expect(errorMessage("", status)).toBe(expected);
      expect(errorMessage("upstream database unavailable", status)).toBe(
        "upstream database unavailable"
      );
      expect(errorMessage("权限不足", status)).toBe("权限不足");
      expect(errorMessage("constructor", status)).toBe("constructor");
      expect(errorMessage("__proto__", status)).toBe("__proto__");
    }
  );
});
