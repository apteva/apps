import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { DEFAULT_SOFTPHONE_AUDIO_OPTIONS, microphoneConstraints, playbackBufferOptions } from "./softphone-audio";

function processors(rate=24000) {
  const ctors: Record<string, any> = {};
  const context = vm.createContext({ sampleRate: rate, currentTime: 0,
    AudioWorkletProcessor: class { port = { messages: [] as any[], postMessage(x: any) { this.messages.push(x); } }; },
    registerProcessor(name: string, ctor: any) { ctors[name] = ctor; },
  });
  vm.runInContext(readFileSync(new URL("./softphone-worklet.js", import.meta.url), "utf8"), context);
  return ctors;
}

function capture(gain: number, amplitude: number) {
  const C = processors()["softphone-capture"];
  const p = new C({ processorOptions: { inputGainDB: gain, highpassFilter: true } });
  for (let block = 0; block < 200; block++) {
    const input = Float32Array.from({ length: 128 }, (_, i) => amplitude * Math.sin(2 * Math.PI * 440 * (block * 128 + i) / 24000));
    p.process([[input]], [[new Float32Array(128)]]);
  }
  const samples = p.port.messages.filter((m: any) => m.length).slice(2).flatMap((m: any) => Array.from(m)) as number[];
  return { rms: Math.sqrt(samples.reduce((sum, v) => sum + v * v, 0) / samples.length), peak: Math.max(...samples.map(Math.abs)) };
}

test("unity microphone gain preserves quiet speech while retaining echo cancellation and limiter", () => {
  expect(DEFAULT_SOFTPHONE_AUDIO_OPTIONS.inputGainDB).toBe(0);
  expect(microphoneConstraints(DEFAULT_SOFTPHONE_AUDIO_OPTIONS).echoCancellation).toBe(true);
  const quiet0 = capture(0, 0.01), quietMinus6 = capture(-6, 0.01);
  expect(20 * Math.log10(quiet0.rms / quietMinus6.rms)).toBeCloseTo(6, 2);
  expect(capture(0, 1).peak).toBeLessThanOrEqual(10 ** (-3 / 20) + 1e-6);
});

// Deterministic 20 ms PCM packets through the real playback worklet, rendered
// in browser-sized 128-sample quanta. A delayed packet blocks later packets,
// matching ordered WebSocket delivery rather than simulating UDP reordering.
function playback(target: number, stallMS: number) {
  const C = processors()["softphone-playback"];
  const p = new C({ processorOptions: { initialTargetMs: target, minTargetMs: target } });
  let next = 0, firstMS = -1, peakTarget = target;
  for (let samples = 0; samples < 24000 * 10; samples += 128) {
    const now = samples / 24;
    while (next * 20 <= now && !(next >= 100 && next < 105 && now < 2000 + stallMS)) {
      p.handleMessage({ frame: new Float32Array(480).fill(0.1), sequence: next++ });
    }
    const out = new Float32Array(128);
    p.process([], [[out]]);
    if (firstMS < 0 && out.some(x => x !== 0)) firstMS = now;
    peakTarget = Math.max(peakTarget, p.targetMs);
  }
  return { target, stallMS, firstMS, underruns: p.underruns, peakTarget, droppedMS: p.droppedSamples / 24 };
}

test("compare 40/60/80 ms playback and retain adaptive recovery after a delivery stall", () => {
  const steady = [40, 60, 80].map(target => playback(target, 0));
  const moderate = [40, 60, 80].map(target => playback(target, 40));
  const stalled = [40, 60, 80].map(target => playback(target, 100));
  console.log("Playback simulation (local worklet, not end-to-end latency):", JSON.stringify({ steady, moderate, stalled }));
  for (const result of steady) { expect(result.underruns).toBe(0); expect(result.droppedMS).toBe(0); }
  expect(steady[2].firstMS - steady[1].firstMS).toBeGreaterThan(15);
  expect(steady[1].firstMS - steady[0].firstMS).toBeGreaterThan(15);
  expect(moderate[0].underruns).toBeGreaterThan(0);
  expect(moderate[1].underruns).toBe(0);
  for (const result of stalled) { expect(result.peakTarget).toBeGreaterThan(result.target); expect(result.peakTarget).toBeLessThanOrEqual(280); }
});

test("playback options support safe A/B profiles and reject invalid bounds", () => {
  expect(playbackBufferOptions({})).toEqual({ initialTargetMs: 60, minTargetMs: 60, maxTargetMs: 280, hardMaxMs: 320, adaptiveReserve:true });
  expect(playbackBufferOptions({ playbackTargetMs: 40 }).minTargetMs).toBe(40);
  expect(playbackBufferOptions({ playbackTargetMs: 80, playbackMinMs: 40, playbackMaxMs: 120 })).toEqual({ initialTargetMs: 80, minTargetMs: 40, maxTargetMs: 120, hardMaxMs: 320, adaptiveReserve:true });
  for (const value of [NaN, Infinity, 0, 39, 281]) expect(() => playbackBufferOptions({ playbackTargetMs: value })).toThrow();
  expect(() => playbackBufferOptions({ playbackTargetMs: 60, playbackMinMs: 80 })).toThrow();
  expect(() => playbackBufferOptions({ playbackTargetMs: 80, playbackMaxMs: 60 })).toThrow();
});

test("live reserve adaptation has a generic fallback and stays within the hard cap",()=>{
 expect(playbackBufferOptions({playbackMaxMs:280,playbackAdaptive:false})).toEqual({initialTargetMs:60,minTargetMs:60,maxTargetMs:280,hardMaxMs:320,adaptiveReserve:false});
 expect(()=>playbackBufferOptions({playbackAdaptive:"yes" as any})).toThrow();
});

for(const rate of [24000,48000])test(`speech leveling at ${rate} Hz with zero trim, noise, silence, peaks and mute`,()=>{
 const C=processors(rate)["softphone-capture"];
 function measure(level:number,kind="voice",enabled=true){
  const p=new C({processorOptions:{inputGainDB:0,nativeOutput:true,speechLeveling:enabled}});
  let seed=17,sum=0,peak=0,count=0;
  for(let i=0;i<rate*2;i++){
   const t=i/rate,x=2*Math.PI*180*t;
   seed=(Math.imul(seed,1664525)+1013904223)>>>0;
   const sample=level*(kind==="noise" ? seed/2147483648-1 : kind==="hum"? Math.sin(x) :
     (0.8+0.4*Math.sin(t*23))*(Math.sin(x)+0.65*Math.sin(3*x+1)+0.41*Math.sin(7*x+1)));
   const y=p.filterAndLimit(sample);
   if(i>=rate){sum+=y*y;count++}peak=Math.max(peak,Math.abs(y));
  }
  expect(p.levelGain).toBeLessThanOrEqual(10**0.9);
  p.port.onmessage({data:{type:"muted",value:true}});
  expect(p.levelGain).toBe(1);
  expect(p.delay.every((v:number)=>v===0)).toBe(true);
  return {rms:Math.sqrt(sum/count),peak};
 }
 for(const level of [0.018,0.045,0.12]){
  const db=20*Math.log10(measure(level).rms);
  expect(db).toBeGreaterThan(-26);expect(db).toBeLessThan(-20);
 }
 for(const kind of ["noise","hum"])expect(measure(0.018,kind).rms).toBeCloseTo(measure(0.018,kind,false).rms,5);
 expect(measure(0).rms).toBe(0);
 expect(measure(1).peak).toBeLessThanOrEqual(10**(-3/20)+1e-6);
});

function pickup(rate = 24000) {
  const processor = new (processors(rate)["softphone-pickup"])();
  function render(input:Float32Array) {
    const out = new Float32Array(input.length);
    for(let i=0;i<input.length;i+=128) {
      processor.process([[input.subarray(i,i+128)]],[[out.subarray(i,i+128)]]);
    }
    return out;
  }
  return {render,control:(data:string)=>processor.port.onmessage({data}),stats:()=>processor.port.messages.at(-1)};
}

for (const rate of [24000,44100,48000]) for (const delay of [200,1500,3000]) {
  test("pickup preserves exact sample order at "+rate+" Hz after "+delay+" ms",()=>{
    const p=pickup(rate);
    const signal=Float32Array.from({length:rate*delay/1000},(_,i)=>.1+.2*(i%997)/997);
    expect(p.render(signal).some(Boolean)).toBeFalse();
    p.control("open");
    const live=new Float32Array(rate/10).fill(-.17);
    const next=new Float32Array(signal.length+live.length+rate/10);
    next.set(live);
    const replay=p.render(next);
    expect(replay.subarray(0,signal.length)).toEqual(signal);
    expect(replay.subarray(signal.length,signal.length+live.length)).toEqual(live);
    expect(p.stats()).toMatchObject({kept_ms:delay,sent_ms:delay,final:true});
    expect(p.stats().catch_up_ms).toBeLessThan(delay+150);
    expect(p.render(live)).toEqual(live);
  });
}

test("silent pickup adds no delay and never emits a cue",()=>{
  const p=pickup(), speech=new Float32Array(480).fill(.25);
  expect(p.render(new Float32Array(72000)).some(Boolean)).toBeFalse();
  p.control("open");
  expect(p.stats()).toMatchObject({sent_ms:0,discarded_ms:3000,catch_up_ms:0,final:true});
  expect(p.render(speech)).toEqual(speech);
});

test("pickup caps pending audio and keeps the beginning on overflow",()=>{
  const p=pickup(), first=new Float32Array(72000).fill(.1);
  p.render(first);
  p.render(new Float32Array(24000).fill(.3));
  p.control("open");
  expect(p.stats()).toMatchObject({kept_ms:3000,discarded_ms:1000});
  expect(p.render(new Float32Array(72000))).toEqual(first);
});

test("mute or cancellation purges held and draining audio permanently",()=>{
  for (const draining of [false,true]) {
    const p=pickup();
    p.render(new Float32Array(24000).fill(.2));
    if(draining){p.control("open");p.render(new Float32Array(2400));}
    p.control("discard");
    p.control("open");
    expect(p.render(new Float32Array(48000)).some(Boolean)).toBeFalse();
    expect(p.stats()).toMatchObject({final:true,sent_ms:draining?100:0});
  }
});
