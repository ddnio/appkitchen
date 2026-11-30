import "@fontsource-variable/inter";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./index.css";
import { App } from "./App";
import { installPreloadErrorRecovery } from "./utils/preloadRecovery";

// An old tab hitting a chunk deleted by a rebuild reloads once to pick up the fresh build.
installPreloadErrorRecovery();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>
);
