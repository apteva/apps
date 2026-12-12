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
