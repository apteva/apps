import { useEffect, useState } from "react";
import { Camera, Feed, request, useVisible } from "./Feed";
export default function CameraCard({
  camera_id,
  installId = 0,
  preview,
}: {
  camera_id: number;
  installId?: number;
  preview?: boolean;
}) {
  const [cam, set] = useState<Camera>(),
    [err, error] = useState("");
  const [expanded, expand] = useState(false);
  const visible = useVisible();
  useEffect(() => {
    if (preview || !visible) return;
    const controller = new AbortController();
    const refresh = async () => {
      try {
        const c = await request(
          installId,
          "/cameras/" + camera_id,
          undefined,
          controller.signal,
        );
        if (!controller.signal.aborted) {
          set(c);
          error("");
        }
      } catch (e: any) {
        if (!controller.signal.aborted) error(e.message);
      }
    };
    refresh();
    const t = setInterval(refresh, 15000);
    return () => {
      clearInterval(t);
      controller.abort();
    };
  }, [camera_id, preview, visible, installId]);
  if (preview)
    return (
      <div style={{ background: "#142632", padding: 24, color: "white" }}>
        Front porch · Preview
      </div>
    );
  if (err || cam?.id !== camera_id) return <span>{err || "Connecting…"}</span>;
  return (
    <section style={{ maxWidth: 420 }}>
      <button aria-expanded={expanded} onClick={() => expand(!expanded)}>
        {cam.name} · {cam.room || cam.model}·{" "}
        {expanded ? "Preview" : "Open live view"}
      </button>
      <Feed key={cam.id} camera={cam} install={installId} detail={expanded} />
    </section>
  );
}
