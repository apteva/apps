import type { Attachment } from "./types";

// Long text pasted into the composer becomes one "Pasted text" block instead
// of filling the input. It is message text, not a file: the sidecar gives the
// agent all of it and counts it toward the size of the message.

/** A paste longer than either becomes a block. */
export const PASTE_BLOCK_CHARS = 2000;
export const PASTE_BLOCK_LINES = 30;
/** Typed and pasted text of one message, in bytes. Same limit as the sidecar. */
export const MESSAGE_TEXT_LIMIT = 256 * 1024;
export const PASTED_TEXT_NAME = "Pasted text.txt";
const PREVIEW_CHARS = 240;

/** A textarea does the same to line endings, so both paths send one text. */
export const normalizePaste = (text: string): string => text.replace(/\r\n?/g, "\n");
export const lineCount = (text: string): number => text.replace(/\n+$/, "").split("\n").length;
export const textBytes = (text: string): number => new TextEncoder().encode(text).length;
export const isLongPaste = (text: string): boolean =>
  Boolean(text.trim()) && (text.length > PASTE_BLOCK_CHARS || lineCount(text) > PASTE_BLOCK_LINES);
export const pastePreview = (text: string): string => Array.from(text.trim().slice(0, PREVIEW_CHARS * 2)).slice(0, PREVIEW_CHARS).join("");
export const pastedBytes = (items: Array<Attachment | undefined>): number =>
  items.reduce((total, item) => total + (item?.pasted ? item.size ?? 0 : 0), 0);
/** Rounded up, so a text just over the limit never reads as the limit itself. */
export const kilobytes = (bytes: number): number => Math.max(1, Math.ceil(bytes / 1024));

export function decodeBase64Text(content: string): string {
  return new TextDecoder().decode(Uint8Array.from(atob(content), char => char.charCodeAt(0)));
}

const errorStatus = (error: unknown): number => {
  const status = (error as { status?: unknown } | null)?.status;
  return typeof status === "number" ? status : 0;
};
/**
 * The sidecar answered and stored nothing, so sending this same message again
 * can never work. A timeout, a lost connection or a server fault leaves the
 * outcome unknown; those are retried with the same message to avoid a double.
 */
export const wasRefused = (error: unknown): boolean => {
  const status = errorStatus(error);
  return status >= 400 && status < 500 && status !== 408;
};
export const isTooLarge = (error: unknown): boolean => errorStatus(error) === 413;
/** Busy is worth another try; anything else refused about an upload is final. */
export const uploadRefused = (error: unknown): boolean => wasRefused(error) && errorStatus(error) !== 429;
/** What the sidecar said, without the "HTTP 400" the reader cannot use. */
export const errorText = (error: unknown): string => {
  const body = (error as { body?: unknown } | null)?.body;
  return typeof body === "string" && body.trim() ? body.trim() : error instanceof Error ? error.message : String(error);
};
