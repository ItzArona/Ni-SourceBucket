import { useEffect, useState } from "react";
import {
  watchServerConnection,
  type ServerConnectionState,
} from "../serverConnection";

export function ServerConnection() {
  const [state, setState] = useState<ServerConnectionState>("offline");
  useEffect(() => watchServerConnection(setState), []);

  return (
    <div
      className="workspace-stamp workspace-connection"
      data-state={state}
      role="status"
      aria-live="polite"
    >
      <span className="status-dot" aria-hidden="true" />
      <span>{state === "connected" ? "已连接" : "离线中"}</span>
    </div>
  );
}
