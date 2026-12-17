// Turns what someone picked or dropped into files plus their destination
// folders. Storage folders only exist through the files inside them, so keeping
// the structure just means giving every file its full folder path.

export interface UploadItem {
  file: File;
  folder: string;
}

export interface UploadSelection {
  items: UploadItem[];
  /** System files such as .DS_Store that nobody meant to upload. */
  skipped: number;
  /** Paths the browser could not read, for example without permission. */
  unreadable: string[];
}

const systemFiles = new Set([".DS_Store", "Thumbs.db", "desktop.ini"]);

function isSystemFile(name: string): boolean {
  return systemFiles.has(name) || name.startsWith("._");
}

function join(folder: string, path: string): string {
  const base = folder.endsWith("/") ? folder : `${folder}/`;
  return path ? `${base}${path}/` : base;
}

/** Files chosen one by one all go straight into the destination folder. */
export function selectFiles(files: Iterable<File>, folder: string): UploadSelection {
  return { items: Array.from(files, (file) => ({ file, folder: join(folder, "") })), skipped: 0, unreadable: [] };
}

/** The folder picker reports "Photos/2026/a.jpg" in webkitRelativePath. */
export function selectFolder(files: Iterable<File>, folder: string): UploadSelection {
  const selection: UploadSelection = { items: [], skipped: 0, unreadable: [] };
  for (const file of files) {
    if (isSystemFile(file.name)) {
      selection.skipped++;
      continue;
    }
    const parents = file.webkitRelativePath.split("/").slice(0, -1).join("/");
    selection.items.push({ file, folder: join(folder, parents) });
  }
  return selection;
}

/**
 * Reads dropped files and folders, including every subfolder.
 *
 * Call this directly in the drop handler: the browser empties DataTransfer as
 * soon as the handler returns, so entries are collected before the first await.
 */
export function selectDropped(data: DataTransfer, folder: string): Promise<UploadSelection> {
  const entries: FileSystemEntry[] = [];
  const loose: File[] = [];
  for (const item of Array.from(data.items)) {
    if (item.kind !== "file") continue;
    const entry = item.webkitGetAsEntry?.();
    if (entry?.isDirectory) {
      entries.push(entry);
      continue;
    }
    const file = item.getAsFile();
    if (file) loose.push(file);
  }
  return readEntries(entries, selectFiles(loose, folder), folder);
}

async function readEntries(roots: FileSystemEntry[], selection: UploadSelection, folder: string): Promise<UploadSelection> {
  async function visit(entry: FileSystemEntry, parents: string): Promise<void> {
    const path = parents ? `${parents}/${entry.name}` : entry.name;
    try {
      if (entry.isDirectory) {
        for (const child of await readDirectory(entry as FileSystemDirectoryEntry)) await visit(child, path);
      } else if (isSystemFile(entry.name)) {
        selection.skipped++;
      } else {
        const file = await new Promise<File>((resolve, reject) => (entry as FileSystemFileEntry).file(resolve, reject));
        selection.items.push({ file, folder: join(folder, parents) });
      }
    } catch {
      selection.unreadable.push(path);
    }
  }
  for (const root of roots) await visit(root, "");
  return selection;
}

async function readDirectory(directory: FileSystemDirectoryEntry): Promise<FileSystemEntry[]> {
  const reader = directory.createReader();
  const children: FileSystemEntry[] = [];
  // Chrome returns at most 100 entries per call and signals the end with none.
  while (true) {
    const batch = await new Promise<FileSystemEntry[]>((resolve, reject) => reader.readEntries(resolve, reject));
    if (!batch.length) return children;
    children.push(...batch);
  }
}

/** One line for the dialog when something in the selection was left out. */
export function selectionNotice({ items, skipped, unreadable }: UploadSelection): string | undefined {
  if (unreadable.length) {
    const more = unreadable.length > 1 ? ` and ${(unreadable.length - 1).toLocaleString()} more` : "";
    return `Could not read ${unreadable[0]}${more}. Everything else was added.`;
  }
  if (!items.length) return skipped ? "That folder only contains system files." : "That folder has no files to upload.";
  return undefined;
}
