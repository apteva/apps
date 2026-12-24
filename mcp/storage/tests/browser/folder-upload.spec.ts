import {test,expect,type Page,type Route} from '@playwright/test';
import {chmodSync,mkdirSync,mkdtempSync,rmSync,writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {dirname,join} from 'node:path';
import {selectDropped,selectFolder,selectionNotice} from '../../ui/uploadSelection';

let root: string;
test.beforeEach(() => { root = mkdtempSync(join(tmpdir(), 'storage-folder-')); });
test.afterEach(() => rmSync(root, {recursive:true, force:true}));

function write(...paths: string[]) {
 for (const path of paths) {
  mkdirSync(dirname(join(root, path)), {recursive:true});
  writeFileSync(join(root, path), path);
 }
}

/** Serves a Storage with one folder, /Clients/, and records where files land. */
async function storage(page: Page, onUpload?: (path: string, route: Route) => Promise<boolean | void>) {
 const uploaded: string[] = [];
 await page.route('**/api/apps/storage/**', async route => {
  const request = route.request(), url = new URL(request.url());
  if (url.pathname.includes('/ui/')) return route.continue();
  if (request.method() === 'POST' && url.pathname.endsWith('/files')) {
   expect(url.searchParams.get('project_id')).toBe('p1');
   expect(url.searchParams.get('install_id')).toBe('42');
   const body = (request.postDataBuffer() ?? Buffer.alloc(0)).toString('utf8');
   const path = body.match(/name="folder"\r\n\r\n([^\r]*)\r\n/)?.[1] + (body.match(/filename="([^"]+)"/)?.[1] ?? '');
   if (await onUpload?.(path, route)) return;
   uploaded.push(path);
   return route.fulfill({json:{id:uploaded.length,name:'x',folder:'/'}});
  }
  const atRoot = url.searchParams.get('folder') === '/';
  const folders = atRoot ? [{name:'Clients',path:'/Clients/'}] : [];
  return route.fulfill({json:{files:[],folders,offset:0,total:folders.length,total_files:0,total_folders:folders.length}});
 });
 await page.goto('/');
 await expect(page.getByRole('button', {name:'Clients', exact:true})).toBeVisible();
 return uploaded;
}

async function openClients(page: Page) {
 await page.getByRole('button', {name:'Clients', exact:true}).click();
 await expect(page.getByRole('navigation', {name:'Current folder'})).toContainText('Clients');
}

const dialog = (page: Page) => page.getByRole('dialog', {name:'Uploads'});
const open = (page: Page) => page.getByRole('button', {name:'Upload', exact:true}).click();

async function chooseFolder(page: Page, path: string) {
 const chooser = page.waitForEvent('filechooser');
 await dialog(page).getByRole('button', {name:'Choose folder', exact:true}).click();
 await (await chooser).setFiles(path);
}

/** Drops real files and folders from disk, which page scripts cannot do. */
async function drop(page: Page, selector: string, files: string[]) {
 const box = (await page.locator(selector).boundingBox())!;
 const at = {x:box.x + box.width / 2, y:box.y + Math.min(box.height / 2, 60)};
 const cdp = await page.context().newCDPSession(page);
 const data = {items:[], files, dragOperationsMask:1};
 for (const type of ['dragEnter', 'dragOver', 'drop'] as const) await cdp.send('Input.dispatchDragEvent', {type, ...at, data});
}

test('choosing a folder keeps its name and every subfolder', async ({page}) => {
 write('Photos/cover.jpg', 'Photos/2026/a.jpg', 'Photos/2026/été & co/a.jpg', 'Photos/.DS_Store', 'Photos/2026/._a.jpg', 'Photos/.gitignore');
 const uploaded = await storage(page);
 await openClients(page);
 await open(page);
 await chooseFolder(page, join(root, 'Photos'));
 await expect(dialog(page).getByText('4 of 4 files uploaded', {exact:true})).toBeVisible();
 expect(uploaded.map(path => path.normalize('NFC')).sort()).toEqual([
  '/Clients/Photos/.gitignore',
  '/Clients/Photos/2026/a.jpg',
  '/Clients/Photos/2026/été & co/a.jpg',
  '/Clients/Photos/cover.jpg',
 ]);
 await expect(dialog(page).getByText('/Clients/Photos/2026/', {exact:true})).toBeVisible();
});

test('choosing files still puts them straight into the open folder', async ({page}) => {
 write('one.txt', 'deep/two.txt');
 const uploaded = await storage(page);
 await openClients(page);
 await open(page);
 const chooser = page.waitForEvent('filechooser');
 await dialog(page).getByRole('button', {name:'Choose files', exact:true}).click();
 await (await chooser).setFiles([join(root, 'one.txt'), join(root, 'deep/two.txt')]);
 await expect(dialog(page).getByText('2 of 2 files uploaded', {exact:true})).toBeVisible();
 expect(uploaded.sort()).toEqual(['/Clients/one.txt', '/Clients/two.txt']);
});

test('dropping files and folders together on the panel keeps the structure', async ({page}) => {
 // More than 100 entries: Chrome returns a directory in batches.
 const many = Array.from({length:130}, (_, i) => `Photos/2026/${i}.jpg`);
 write(...many, 'Photos/raw/x/y.raw', 'Photos/.DS_Store', 'loose.txt');
 const uploaded = await storage(page);
 await openClients(page);
 await drop(page, '.storage-browser', [join(root, 'Photos'), join(root, 'loose.txt')]);
 await expect(dialog(page).getByText('132 of 132 files uploaded', {exact:true})).toBeVisible({timeout:20000});
 expect(uploaded.sort()).toEqual([...many, 'Photos/raw/x/y.raw', 'loose.txt'].map(path => `/Clients/${path}`).sort());
});

test('dropping a folder on the dialog uploads it once', async ({page}) => {
 write('Docs/a/b.txt');
 const uploaded = await storage(page);
 await open(page);
 await drop(page, '.storage-transfers .border-dashed', [join(root, 'Docs')]);
 await expect(dialog(page).getByText('1 of 1 files uploaded', {exact:true})).toBeVisible();
 await page.waitForTimeout(300);
 expect(uploaded).toEqual(['/Docs/a/b.txt']);
});

test('a folder without usable files says so instead of doing nothing', async ({page}) => {
 mkdirSync(join(root, 'Empty/inner'), {recursive:true});
 write('Junk/.DS_Store');
 const uploaded = await storage(page);
 await drop(page, '.storage-browser', [join(root, 'Empty')]);
 await expect(dialog(page).getByText('That folder has no files to upload.')).toBeVisible();
 await drop(page, '.storage-transfers .border-dashed', [join(root, 'Junk')]);
 await expect(dialog(page).getByText('That folder only contains system files.')).toBeVisible();
 expect(uploaded).toEqual([]);
});

test('an unreadable subfolder is reported and the rest still uploads', async ({page}) => {
 test.skip(process.getuid?.() === 0, 'root can read every folder');
 write('Docs/ok.txt', 'Docs/locked/secret.txt');
 chmodSync(join(root, 'Docs/locked'), 0o000);
 try {
  const uploaded = await storage(page);
  await drop(page, '.storage-browser', [join(root, 'Docs')]);
  await expect(dialog(page).getByText('1 of 1 files uploaded', {exact:true})).toBeVisible();
  await expect(dialog(page).getByText('Could not read Docs/locked. Everything else was added.')).toBeVisible();
  expect(uploaded).toEqual(['/Docs/ok.txt']);
 } finally {
  chmodSync(join(root, 'Docs/locked'), 0o700);
 }
});

test('small files upload three at a time and a retry returns to the same subfolder', async ({page}) => {
 write(...Array.from({length:12}, (_, i) => `Set/sub/${i}.txt`));
 let running = 0, peak = 0, failed = false;
 const uploaded = await storage(page, async (path, route) => {
  peak = Math.max(peak, ++running);
  await new Promise(resolve => setTimeout(resolve, 60));
  running--;
  if (path === '/Set/sub/5.txt' && !failed) {
   failed = true;
   await route.fulfill({status:503, body:'Temporary interruption'});
   return true;
  }
 });
 await open(page);
 await chooseFolder(page, join(root, 'Set'));
 await expect(dialog(page).getByText('11 of 12 files uploaded', {exact:true})).toBeVisible();
 expect(peak).toBe(3);
 expect(uploaded).not.toContain('/Set/sub/5.txt');
 await dialog(page).getByRole('button', {name:'Retry 5.txt', exact:true}).click();
 await dialog(page).getByRole('button', {name:/^All/}).click();
 await expect(dialog(page).getByText('12 of 12 files uploaded', {exact:true})).toBeVisible();
 expect(uploaded).toContain('/Set/sub/5.txt');
 expect(new Set(uploaded).size).toBe(12);
});

test('a large file uploads alone, in its own subfolder', async ({page}) => {
 write('Mix/a.txt', 'Mix/b.txt', 'Mix/z.txt');
 mkdirSync(join(root, 'Mix/video'));
 writeFileSync(join(root, 'Mix/video/big.bin'), Buffer.alloc(26 * 1024 * 1024));
 let small = 0, large = false, overlapped = false, folder = '';
 const uploaded = await storage(page, async () => {
  small++;
  overlapped ||= large;
  await new Promise(resolve => setTimeout(resolve, 80));
  small--;
 });
 await page.route('**/api/apps/storage/uploads?**', async route => {
  if (route.request().method() === 'GET') {
   large = true;
   overlapped ||= small > 0;
   await new Promise(resolve => setTimeout(resolve, 200));
   return route.fulfill({json:{max_file_bytes:1024 ** 3, max_pending_bytes:1024 ** 3}});
  }
  folder = route.request().postDataJSON().folder;
  large = false;
  return route.fulfill({json:{was_existing:true, file:{id:9, name:'big.bin'}}});
 });
 await open(page);
 await chooseFolder(page, join(root, 'Mix'));
 await expect(dialog(page).getByText('4 of 4 files uploaded', {exact:true})).toBeVisible();
 expect(folder).toBe('/Mix/video/');
 expect(overlapped).toBe(false);
 expect(uploaded).toHaveLength(3);
});

test('a very large folder lists only the first 1,000 rows', async ({page}) => {
 write(...Array.from({length:1005}, (_, i) => `Big/${i}.txt`));
 let release = () => {};
 const gate = new Promise<void>(resolve => { release = resolve; });
 try {
  await storage(page, () => gate);
  await open(page);
  await chooseFolder(page, join(root, 'Big'));
  await expect(dialog(page).getByText('Showing the first 1,000 of 1,005 files.', {exact:true})).toBeVisible();
  await expect(dialog(page).getByRole('button', {name:/^Cancel \d/})).toHaveCount(1000);
 } finally {
  release();
 }
});

test('selection helpers join paths and summarise problems', async () => {
 const file = (path: string) => ({name:path.split('/').at(-1), webkitRelativePath:path}) as File;
 const picked = selectFolder([file('A/b/c.txt'), file('A/Thumbs.db')], '/x');
 expect(picked.items.map(item => item.folder)).toEqual(['/x/A/b/']);
 expect(picked.skipped).toBe(1);
 expect(selectionNotice(picked)).toBeUndefined();
 expect(selectionNotice({items:[], skipped:0, unreadable:['a', 'b', 'c']})).toBe('Could not read a and 2 more. Everything else was added.');
 // Browsers without entry support still accept plain files.
 const plain = file('note.txt');
 const data = {items:[{kind:'string'}, {kind:'file', getAsFile:() => plain}]} as unknown as DataTransfer;
 expect((await selectDropped(data, '/x/')).items).toEqual([{file:plain, folder:'/x/'}]);
});

test('uploads continue while another page is open, and Cancel all stops the rest', async ({page}) => {
 write(...Array.from({length:12}, (_, i) => `Set/${i}.txt`));
 let gate = Promise.resolve(), release = () => {};
 const hold = () => { gate = new Promise<void>(resolve => { release = resolve; }); };
 const guarded = () => page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', {cancelable:true})));
 hold();
 const uploaded = await storage(page, () => gate);
 expect(await guarded()).toBe(false);
 await open(page);
 await chooseFolder(page, join(root, 'Set'));
 await expect(dialog(page).getByRole('button', {name:'Queued 9', exact:true})).toBeVisible();
 expect(await guarded()).toBe(true);
 await page.evaluate(() => (window as any).openProject(null));
 await expect(page.getByText('Another page')).toBeVisible();
 release(); hold();
 await expect.poll(() => uploaded.length).toBe(3);
 await page.evaluate(() => (window as any).openProject('p1'));
 await page.getByRole('button', {name:/^Transfers/}).click();
 await expect(dialog(page).getByText('3 of 12 files uploaded', {exact:true})).toBeVisible();
 await dialog(page).getByRole('button', {name:'Cancel all', exact:true}).click();
 await expect(dialog(page).getByText('3 of 3 files uploaded · 9 cancelled', {exact:true})).toBeVisible();
 release();
 await page.waitForTimeout(200);
 expect(uploaded.length).toBeLessThanOrEqual(6);
 expect(await guarded()).toBe(false);
});
