import { expect, test } from "bun:test";
import { needsRecordingRefresh, panelCalls } from "./call-panel-state";
test("history cannot hide a live call, resurrect an expired offer or override a newer status", () => {
  const active = {id:"long",status:"in-progress",placedAt:"2026-01-01T10:00:00Z"};
  const ended = {...active,id:"done",status:"completed"};
  const history = Array.from({length:100}, (_,i)=>({...ended,id:String(i),placedAt:"2026-01-01T11:00:00Z"}));
  expect(panelCalls([active],history)).toEqual([active,...history]);
  expect(panelCalls([ended],[active,{...ended,status:"pending"}])).toEqual([ended]);
  expect(panelCalls([active],[{...active,status:"completed"}])).toEqual([active]);
});
test("recording polling stops after a missed call or blocked import but follows a delayed recording", () => {
  const missed={recordingMode:"always",answeredAt:"",status:"no-answer"};
  expect(needsRecordingRefresh(missed,[])).toBe(false);
  const answered={...missed,status:"completed",answeredAt:"2026-01-01T10:00:00Z"};
  expect(needsRecordingRefresh(answered,[])).toBe(true);
  expect(needsRecordingRefresh(answered,[{storage_status:"failed",retry_blocked:true}])).toBe(false);
  expect(needsRecordingRefresh(answered,[{storage_status:"stored"}])).toBe(false);
});
test("completed calls age into history without leaving an expired offer", () => {
  const offer = {id:"long",status:"pending",placedAt:"2026-01-01T10:00:00Z"};
  const done = {...offer,status:"completed"};
  expect(panelCalls([],panelCalls([done],[offer]))).toEqual([done]);
  expect(panelCalls([],[offer])).toEqual([]);
});
test("live updates respect the search and never cut loaded pages", () => {
  const at = (i:number) => new Date(Date.UTC(2026,0,1) - i*60000).toISOString();
  const history = Array.from({length:200}, (_,i)=>({id:String(i),status:"completed",placedAt:at(i)}));
  const live = {id:"live",status:"in-progress",placedAt:at(-1)}, ended = {id:"ended",status:"completed",placedAt:at(-2)};
  expect(panelCalls([live],history,{limit:200})).toHaveLength(201);
  expect(panelCalls([live,ended],history.slice(0,1),{matches:()=>false}).map(c=>c.id)).toEqual(["0"]);
  // A listed call that changes stays, with its newer state.
  expect(panelCalls([{...history[0],status:"failed"}],history.slice(0,1),{matches:()=>false})[0].status).toBe("failed");
  expect(panelCalls([live,ended],[],{liveOnly:true}).map(c=>c.id)).toEqual(["live"]);
});
