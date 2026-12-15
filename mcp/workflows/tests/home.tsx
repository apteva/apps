import { createRoot } from "react-dom/client";
import Overview from "../ui/WorkflowOverviewWidget.mjs";
import Runs from "../ui/WorkflowRunsWidget.mjs";
const q = new URLSearchParams(location.search);
const props = {
  installId: 42,
  projectId: q.get("project") || undefined,
  dashboardScope: q.has("project") ? "project" : "global",
  widgetSize: q.has("full") ? "full" : "half",
};
createRoot(document.querySelector("main")!).render(
  <>
    <Overview {...props} />
    <Runs {...props} />
  </>,
);
