export interface PickupSpeechStats {
  kept_ms: number;
  sent_ms: number;
  discarded_ms: number;
  catch_up_ms: number;
}

export type PickupReporter = (stats: PickupSpeechStats) => void;

// One microphone graph per answer attempt, shared only across initial transport
// selection. The silent sink pulls the worklet even while HTTP is in flight.
export class PickupSpeech {
  readonly node: AudioWorkletNode;
  committed = false;
  opened = false;
  private finished = false;
  private discarded = false;
  private last = { kept_ms: 0, sent_ms: 0, discarded_ms: 0, catch_up_ms: 0 };
  private readonly track: MediaStreamTrack;
  private readonly sink: GainNode;

  constructor(context: AudioContext, stream: MediaStream, private report: PickupReporter) {
    this.track = stream.getAudioTracks()[0];
    const source = context.createMediaStreamSource(stream);
    this.sink = context.createGain();
    this.sink.gain.value = 0;
    this.node = new AudioWorkletNode(context, "softphone-pickup", {
      channelCount: 1, channelCountMode: "explicit", outputChannelCount: [1],
    });
    this.node.port.onmessage = ({data}) => {
      const { final, ...stats } = data;
      this.last = stats;
      if (final) this.finish();
    };
    this.track.addEventListener("mute", this.discard);
    this.track.addEventListener("ended", this.discard);
    source.connect(this.node).connect(this.sink).connect(context.destination);
    if (this.track.muted || !this.track.enabled) this.discard();
  }

  open() {
    if (this.opened || this.discarded) return;
    this.opened = true;
    this.node.port.postMessage("open");
  }

  discard = () => {
    if (this.finished || this.discarded) return;
    this.discarded = true;
    this.node.port.postMessage("discard");
  };

  close() {
    if (this.finished) return;
    this.discard();
    // Context close can prevent a last worklet message. Account for the
    // unplayed prefix from the most recent checkpoint in that case.
    this.last.discarded_ms = Math.max(this.last.discarded_ms, this.last.kept_ms - this.last.sent_ms);
    this.finish();
  }

  private finish() {
    if (this.finished) return;
    this.finished = true;
    this.track.removeEventListener("mute", this.discard);
    this.track.removeEventListener("ended", this.discard);
    this.node.port.onmessage = null;
    this.sink.disconnect();
    this.report(this.last);
  }
}
