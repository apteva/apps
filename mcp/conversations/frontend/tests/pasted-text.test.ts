import {describe,expect,test} from "bun:test";
import {catalog} from "../src/locales";
import {decodeBase64Text,errorText,isLongPaste,isTooLarge,kilobytes,lineCount,MESSAGE_TEXT_LIMIT,normalizePaste,pastedBytes,pastePreview,textBytes,uploadRefused,wasRefused} from "../src/pastedTextModel";

describe("pasted text",()=>{
 test("folds past 2,000 characters or 30 lines, never at the limit",()=>{
  expect(isLongPaste("a".repeat(2000))).toBe(false);expect(isLongPaste("a".repeat(2001))).toBe(true);
  expect(isLongPaste(Array(30).fill("x").join("\n"))).toBe(false);expect(isLongPaste(Array(31).fill("x").join("\n"))).toBe(true);
  // A final newline is not another line, and blank text is nothing to fold.
  expect(isLongPaste(Array(30).fill("x").join("\n")+"\n")).toBe(false);
  expect(isLongPaste("\n".repeat(3000))).toBe(false);expect(isLongPaste("")).toBe(false);
 });
 test("counts lines and bytes like the sidecar",()=>{
  expect(lineCount("one")).toBe(1);expect(lineCount("one\ntwo\n\n")).toBe(2);expect(lineCount(normalizePaste("a\r\nb\rc"))).toBe(3);
  expect(textBytes("é€")).toBe(5);expect(MESSAGE_TEXT_LIMIT).toBe(262144);
  expect(kilobytes(262144)).toBe(256);expect(kilobytes(262145)).toBe(257);expect(kilobytes(3)).toBe(1);
  expect(pastedBytes([{type:"file",size:9},{type:"file",pasted:true,size:5},undefined])).toBe(5);
 });
 test("previews whole characters and reads the text back unchanged",()=>{
  const preview=pastePreview("  \n"+"😀".repeat(400));
  expect(Array.from(preview)).toHaveLength(240);expect(preview.includes("\ufffd")).toBe(false);
  const text="Grüße\n€ 12 😀";expect(decodeBase64Text(Buffer.from(text).toString("base64"))).toBe(text);
 });
 test("only an answer that stored nothing counts as refused",()=>{
  for(const status of [400,401,403,404,409,413,429])expect(wasRefused({status})).toBe(true);
  for(const error of [{status:408},{status:500},{status:502},{status:0},new Error("lost response"),new TypeError("Failed to fetch"),null])expect(wasRefused(error)).toBe(false);
  expect(isTooLarge({status:413})).toBe(true);expect(uploadRefused({status:403})).toBe(true);expect(uploadRefused({status:429})).toBe(false);
  expect(errorText({status:409,body:"conversation is archived or unavailable\n"})).toBe("conversation is archived or unavailable");expect(errorText(new Error("lost"))).toBe("lost");
 });
 test("copy exists in every language with the same placeholders",()=>{
  for(const [key,value] of Object.entries(catalog)){
   if(!/^(paste\.|chat\.(messageTooLong|sendRefused)|message\.showMore)/.test(key))continue;
   const marks=(value as string[]).map(text=>[...text.matchAll(/\{\w+\}/g)].map(m=>m[0]).sort().join());
   expect(value).toHaveLength(3);expect(new Set(marks).size).toBe(1);
  }
 });
});
