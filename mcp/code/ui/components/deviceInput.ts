export type DeviceInput =
  | { kind: "tap"; x: number; y: number }
  | { kind: "swipe"; x: number; y: number; x2: number; y2: number; ms: number }
  | { kind: "key"; key: string }
  | { kind: "text"; text: string };

export async function sendDeviceInput(
  socket: Pick<WebSocket, "readyState" | "send"> | null,
  inputUrl: string | undefined,
  payload: DeviceInput,
) {
  // A successful send queues the input. Replaying it over HTTP after a
  // disconnect or a worker error could double-tap or type the text twice.
  if (socket?.readyState === WebSocket.OPEN) {
    try {
      socket.send(JSON.stringify({ type: "input", ...payload }));
      return;
    } catch (error) {
      if (!inputUrl) throw error;
    }
  }

  if (!inputUrl) throw new Error("The live connection is unavailable.");
  const response = await fetch(inputUrl, {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  if (!response.ok) {
    const body = await response.json().catch(() => ({}));
    throw new Error(body.error || response.statusText);
  }
}
