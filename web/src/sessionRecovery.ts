import { api, ApiError, clearCredentials } from "./api";

export async function logoutSession(refresh: () => void): Promise<void> {
  try {
    await api.logout();
  } catch (error) {
    // An expired or revoked session is already logged out on the server.
    if (!(error instanceof ApiError && error.status === 401)) throw error;
  }
  clearCredentials();
  refresh();
}
