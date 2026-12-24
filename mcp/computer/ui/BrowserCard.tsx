import { useEffect, useState } from "react";
import { AppCardHeader, Card, DataList } from "@apteva/ui-kit";
import { BACKEND_LABEL, panelURL, sessionTitle, sessionURL } from "./shared";

interface SessionInfo {
  session_id: string;
  backend: string;
  current_url: string;
  status: string;
  target?: { kind: string; device_id?: string };
}

interface Props {
  session_id?: string;
  /** v0.7.57 compatibility */
  instance_id?: string;
  backend?: string;
  url?: string;
  status?: string;
  projectId?: string;
  installId?: number;
  appName?: string;
  preview?: boolean;
}

export default function BrowserCard(props: Props) {
  const id = props.session_id ?? props.instance_id ?? "";
  const [remote, setRemote] = useState<SessionInfo | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    if (props.preview || !id) return;
    let active = true;
    setRemote(null);
    setFailed(false);
    fetch(sessionURL(id, "presentation", props.projectId, props.installId, props.appName), { credentials: "include" })
      .then((response) => {
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        return response.json();
      })
      .then((body) => active && setRemote(body.session))
      .catch(() => active && setFailed(true));
    return () => {
      active = false;
    };
  }, [id, props.preview, props.projectId, props.installId, props.appName]);

  const session: SessionInfo = remote ?? {
    session_id: id || (props.preview ? "br_example" : ""),
    backend: props.backend ?? (props.preview ? "local" : ""),
    current_url: props.url ?? (props.preview ? "https://example.com/" : ""),
    // Never call a session active before the app has said so.
    status: props.preview ? props.status ?? "active" : failed || !id ? "unavailable" : "loading",
  };
  const title = remote || props.preview || session.current_url ? sessionTitle(session) : failed || !id ? "Session unavailable" : "Browser session";

  return (
    <Card>
      <AppCardHeader
        title={title}
        subtitle={BACKEND_LABEL[session.backend] ?? session.backend}
        status={{
          label: session.status,
          variant: session.status === "active" ? "active" : "muted",
        }}
        action={props.preview || !id ? undefined : { label: "Open", href: panelURL(session.session_id, props.projectId, props.installId, props.appName) }}
      />
      <div className="px-4 py-3 border-t border-border">
        <DataList
          items={[
            { label: "URL", value: session.current_url || "-" },
            { label: "Session", value: session.session_id || "-" },
          ]}
        />
      </div>
    </Card>
  );
}
