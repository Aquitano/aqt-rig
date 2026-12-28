import { QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { createRoot } from "react-dom/client";
import { queryClient } from "./hub";
import { router } from "./router";
import "./app.css";
import "./pages.css";
import "./features/forge/forge.css";
import "./features/agents/agents.css";
import "./features/services/services.css";
import "./features/settings/settings.css";

const container = document.getElementById("root");
if (!container) {
  throw new Error("index.html has no #root element");
}

createRoot(container).render(
  <QueryClientProvider client={queryClient}>
    <RouterProvider router={router} />
  </QueryClientProvider>,
);
