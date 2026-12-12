import { ApiError, request } from "./api";

export interface AdminProfile {
  username: string;
  display_name: string;
  avatar: string;
}

function validateProfile(value: AdminProfile): AdminProfile {
  if (
    !value ||
    typeof value.username !== "string" ||
    !value.username ||
    typeof value.display_name !== "string" ||
    typeof value.avatar !== "string"
  )
    throw new ApiError("管理员资料 API 返回不兼容的数据。", 200);
  return value;
}

export const profileApi = {
  load: async () =>
    validateProfile(await request<AdminProfile>("/auth/profile")),
  save: async (body: { display_name?: string; avatar?: string }) =>
    validateProfile(
      await request<AdminProfile>("/auth/profile", {
        method: "PATCH",
        body: JSON.stringify(body),
      })
    ),
  uploadAvatar: async (file: File) => {
    const body = new FormData();
    body.set("file", file);
    return validateProfile(
      await request<AdminProfile>("/auth/avatar", { method: "POST", body })
    );
  },
};

export function safeImageSource(
  source: string | undefined | null
): string | undefined {
  return source &&
    /^data:image\/(?:png|jpeg|webp);base64,[A-Za-z0-9+/]+={0,2}$/.test(source)
    ? source
    : undefined;
}

export function displayNameError(name: string): string | undefined {
  if ([...name].length > 64 || new TextEncoder().encode(name).length > 128)
    return "显示名称最多 64 个字符、128 个 UTF-8 字节。";
  if (/[\u0000-\u001f\u007f]/.test(name)) return "显示名称不能包含控制字符。";
  return undefined;
}
