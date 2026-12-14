import { createRoot } from "react-dom/client";
import Panel from "../ui/WorkflowsPanel.mjs";

type Update = { topic: string; data: { id: number } };
declare global {
  interface Window {
    refreshWorkflow?: () => void;
    __aptevaAppEvents: {
      subscribe(
        app: string,
        pid: string,
        handler: (event: Update) => void,
      ): () => void;
    };
  }
}

window.__aptevaAppEvents = {
  subscribe(_app, _pid, handler) {
    window.refreshWorkflow = () =>
      handler({ topic: "workflow.updated", data: { id: 1 } });
    return () => {
      delete window.refreshWorkflow;
    };
  },
};

createRoot(document.getElementById("root")!).render(
  <Panel appName="workflows" projectId="demo" installId={2} />,
);
