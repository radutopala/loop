import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@fontsource/jetbrains-mono/400.css";
import "@fontsource/jetbrains-mono/700.css";
import App from "./App";
import { bootstrapTokenFromHash, watchTokenHash } from "./api/api";
import { followFragmentLink } from "./utils/markdownSafe";

// Before anything reads location.hash (the app reads channel links from it).
bootstrapTokenFromHash();
watchTokenHash();
// A rendered Markdown's #heading link scrolls its own pane, not the router.
document.addEventListener("click", followFragmentLink);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
