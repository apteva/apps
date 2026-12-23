/** Opens the chosen microphone, or the system default when that one is no
 * longer connected. Permission and "no microphone at all" errors still reach
 * the caller, because no other device can answer them. */
export async function openMicrophone(constraints: MediaTrackConstraints): Promise<MediaStream> {
  try { return await navigator.mediaDevices.getUserMedia({ audio: constraints }); }
  catch (error) {
    if (!constraints.deviceId || !["OverconstrainedError", "NotFoundError"].includes((error as Error)?.name)) throw error;
    const { deviceId: _missing, ...rest } = constraints;
    return navigator.mediaDevices.getUserMedia({ audio: rest });
  }
}

/** A notice when the open microphone is not the chosen one. */
export function microphoneNotice(chosen: string | undefined, track: MediaStreamTrack): string | undefined {
  const used = track.getSettings?.().deviceId;
  return chosen && used && used !== chosen ? "The selected microphone is not connected. Using the default microphone." : undefined;
}

/** Plays through the chosen speaker. A missing one must not cost the call its
 * audio, so playback then stays on the system default. Resolves to a notice. */
export async function selectOutput(context: AudioContext, chosen?: string): Promise<string | undefined> {
  const output = context as AudioContext & { setSinkId?(id: string): Promise<void> };
  if (!chosen || !output.setSinkId) return undefined;
  try { await output.setSinkId(chosen); return undefined; }
  catch { return "The selected speaker is not available. Using the default speaker."; }
}
