import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import { App } from "./App";
import { initTheme, ThemeProvider } from "./theme";
import "./styles.css";

initTheme();

const root = document.getElementById("root");
if (!root) throw new Error("应用挂载节点缺失");
createRoot(root).render(
  <StrictMode>
    <ThemeProvider>
      <BrowserRouter>
        <App />
      </BrowserRouter>
    </ThemeProvider>
  </StrictMode>
);
