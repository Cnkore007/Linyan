import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { setupAppearance } from "./appearance/lake.js";
import "./styles/theme.css";
import { App } from "./App";

void setupAppearance();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>
);
