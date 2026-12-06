import {test,expect,type Page} from '@playwright/test';
import {mkdtempSync,openSync,ftruncateSync,closeSync,rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
const row=(id:number,name:string,visibility='private')=>({id,name,folder:'/',size_bytes:5,content_type:'text/plain',sha256:'abc',visibility,created_at:'2026-09-05',url:`http://127.0.0.1:19180/api/apps/storage/public/files/${id}/content?project_id=p1&install_id=42`});
function browse(files: ReturnType<typeof row>[] = [], folders: {name: string; path: string}[] = [], offset = 0, total = files.length + folders.length) {
 return { files, folders, offset, total, total_files: total - folders.length, total_folders: folders.length };
}
async function openUploads(page: Page) {
 await page.getByRole('button', {name:'Upload files', exact:true}).click();
 return page.getByRole('dialog', {name:'Uploads'});
}
test('live file events refresh the listing without flashing controls', async ({page}) => {
 let revision = 0;
 await page.route('**/api/apps/storage/**', async route => {
  const u = new URL(route.request().url());
  if (u.pathname.includes('/ui/')) return route.continue();
  if (revision > 0) await new Promise(resolve => setTimeout(resolve, 200));
  return route.fulfill({json: browse([row(1, `note-${revision}.txt`)], [], 0, 26)});
 });
 await page.goto('/');
 await expect(page.getByText('note-0.txt', {exact: true})).toBeVisible();
 await page.getByPlaceholder('new folder…').fill('drafts');
 await expect(page.getByRole('button', {name: '+ Folder', exact: true})).toBeEnabled();
 // Observe every disabled-state change, including flashes too short for polling.
 await page.evaluate(() => {
  const controls = [...document.querySelectorAll('button')].filter(button =>
   ['Upload files', '+ Folder', 'Next'].includes(button.textContent || ''));
  (window as any).disabledChanges = [];
  const observer = new MutationObserver(records => {
   (window as any).disabledChanges.push(...records.map(record => (record.target as HTMLElement).textContent));
  });
  controls.forEach(button => observer.observe(button, {attributes: true, attributeFilter: ['disabled']}));
 });
 for (const topic of ['file.added', 'file.updated', 'file.deleted']) {
  revision++;
  await page.evaluate(topic => (window as any).fireStorageEvent({topic, install_id: 42}), topic);
  await expect(page.getByText(`note-${revision}.txt`, {exact: true})).toBeVisible();
 }
 expect(await page.evaluate(() => (window as any).disabledChanges)).toEqual([]);
});
test('selection follows visibility changes and paginated lists',async({page})=>{
 let visibility='public';const offsets:string[]=[];
 await page.route('**/api/apps/storage/**',async route=>{if(new URL(route.request().url()).pathname.includes("/ui/"))return route.continue();const r=route.request(),u=new URL(r.url());expect(u.searchParams.get('project_id')).toBe('p1');expect(u.searchParams.get('install_id')).toBe('42');
 if(u.pathname.endsWith('/folders'))return route.fulfill({json:{folders:[]}});
 if(r.method()==='PATCH'){visibility=r.postDataJSON().visibility;return route.fulfill({json:{file:row(1,'note.txt',visibility)}})}
 if(u.pathname.endsWith('/browse')){const offset=Number(u.searchParams.get('offset'));offsets.push(String(offset));return route.fulfill({json:browse([row(offset === 25 ? 2 : 1, offset === 25 ? 'page-two.txt' : 'note.txt',visibility)],[],offset,26)})}
 return route.fulfill({body:'hello',contentType:'text/plain'});
 });
 await page.goto('/');await page.getByRole('row').filter({hasText:'note.txt'}).click();await page.getByRole('button',{name:'Make private',exact:true}).click();
 await expect(page.getByRole('button',{name:'Revoke links'})).toBeVisible();await expect(page.getByRole('button',{name:'Share',exact:true})).toBeVisible();
 await page.getByRole('button',{name:'Next',exact:true}).click();await expect(page.getByText('page-two.txt',{exact:true})).toBeVisible();await expect(page.getByRole('button',{name:'Close',exact:true})).toHaveCount(0);expect(offsets).toContain('25');
});
test('a late root refresh cannot overwrite the newly opened folder',async({page})=>{
 let delay=false;
 await page.route('**/api/apps/storage/**',async route=>{if(new URL(route.request().url()).pathname.includes("/ui/"))return route.continue();const u=new URL(route.request().url()),folder=u.searchParams.get('folder')||u.searchParams.get('parent');if(delay&&folder==='/')await new Promise(r=>setTimeout(r,350));
 return route.fulfill({json:browse([row(1,folder==='/notes/'?'inside.txt':'root.txt')],folder==='/'?[{name:'notes',path:'/notes/'}]:[])}).catch(()=>{});
 });
 await page.goto('/');await expect(page.getByText('root.txt',{exact:true})).toBeVisible();delay=true;
 const refresh = page.waitForRequest('**/api/apps/storage/browse?**');
 await page.evaluate(()=>{(window as any).fireStorageEvent({topic:'file.updated',install_id:42})});await refresh;
 await page.getByRole('button',{name:'notes',exact:true}).click();await expect(page.getByText('inside.txt',{exact:true})).toBeVisible();await page.waitForTimeout(500);await expect(page.getByText('root.txt',{exact:true})).toHaveCount(0);
});
test('batch uploads continue after one failure and folder errors are visible',async({page})=>{
 let posts=0;
 await page.route('**/api/apps/storage/**',async route=>{if(new URL(route.request().url()).pathname.includes("/ui/"))return route.continue();const r=route.request(),u=new URL(r.url());if(r.method()==='POST'){posts++;return route.fulfill(posts===2?{json:row(2,'good.txt')}:{status:500,body:'write failed'})}return route.fulfill({json:browse()})});
 await page.goto('/');await (await openUploads(page)).locator('input[type=file]').setInputFiles([{name:'bad.txt',mimeType:'text/plain',buffer:Buffer.from('bad')},{name:'good.txt',mimeType:'text/plain',buffer:Buffer.from('good')}]);
 await expect.poll(()=>posts).toBe(2);await expect(page.getByText(/write failed/)).toBeVisible();
 await page.getByRole('button',{name:'Hide',exact:true}).click();
 const dialog=page.waitForEvent('dialog');await page.getByPlaceholder(/folder/i).fill('new-folder');await page.getByRole('button',{name:'+ Folder',exact:true}).click();const d=await dialog;expect(d.message()).toContain('Create folder failed');await d.accept();await expect(page.getByPlaceholder(/folder/i)).toHaveValue('new-folder');
});

test('553 dropped files stay manageable while browsing another folder', async ({page}) => {
 const filenames = Array.from({length:553}, (_, i) => `photo-${i + 1}.jpg`);
 const posted: string[] = [];
 let unblock: () => void = () => {};
 const waitForFirst = new Promise<void>(resolve => { unblock = resolve; });
 await page.route('**/api/apps/storage/**', async route => {
  const request = route.request();
  const url = new URL(request.url());
  if (url.pathname.includes('/ui/')) return route.continue();
  if (request.method() === 'POST' && url.pathname.endsWith('/files')) {
   const data = request.postData() ?? '';
   const filename = data.match(/filename="([^"]+)"/)?.[1] ?? '';
   expect(data).toMatch(/name="folder"\r\n\r\n\/\r\n/);
   posted.push(filename);
   if (filename === 'photo-1.jpg') await waitForFirst;
   if (filename === 'photo-2.jpg' && posted.filter(name => name === filename).length === 1) {
    return route.fulfill({ status: 503, body: 'Temporary interruption' });
   }
   return route.fulfill({ json: row(posted.length, filename) });
  }
  const root = url.searchParams.get('folder') === '/';
  return route.fulfill({ json: root
   ? browse([], [{ name:'Archive', path:'/Archive/' }])
   : browse([row(1, 'Existing.txt')]) });
 });
 try {
  await page.goto('/');
  await expect(page.getByRole('button', {name:'Archive', exact:true})).toBeVisible();
  await page.locator('.storage-browser').evaluate((element, names) => {
   const dataTransfer = new DataTransfer();
   for (const name of names) dataTransfer.items.add(new File(['test'], name, {type:'image/jpeg'}));
   element.dispatchEvent(new DragEvent('drop', {bubbles:true, cancelable:true, dataTransfer}));
  }, filenames);
  const uploads = page.getByRole('dialog', {name:'Uploads'});
  await expect(uploads.getByRole('button', {name:'Queued 552', exact:true})).toBeVisible();
  await uploads.getByRole('button', {name:'Queued 552', exact:true}).click();
  const list = uploads.getByRole('list', {name:'Files in transfer queue'});
  expect(await list.evaluate(el => el.scrollHeight > el.clientHeight)).toBe(true);
  await uploads.getByRole('button', {name:'Cancel photo-553.jpg', exact:true}).click();
  await uploads.getByRole('button', {name:'Hide', exact:true}).click();
  await page.getByRole('button', {name:'Archive', exact:true}).click();
  await expect(page.getByRole('button', {name:'Existing.txt', exact:true})).toBeVisible();
  unblock();
  await expect.poll(() => posted.length, {timeout: 20000}).toBe(552);
  await page.getByRole('button', {name:/^Transfers.*1 failed/}).click();
  await uploads.getByRole('button', {name:'Failed 1', exact:true}).click();
  await expect(uploads.getByText('Temporary interruption', {exact:false})).toBeVisible();
  await uploads.getByRole('button', {name:'Retry failed', exact:true}).click();
  await expect(uploads.getByText('552 of 552 files uploaded · 1 cancelled', {exact:true})).toBeVisible();
  expect(posted.filter(name => name === 'photo-2.jpg')).toHaveLength(2);
  expect(posted).not.toContain('photo-553.jpg');
 } finally {
  unblock();
 }
});

test('121-file folder has exact pages, size changes, sort, and a lazy thumbnail', async ({page}) => {
 const files = Array.from({length:121}, (_, i) => ({
  ...row(i + 1, `Photo ${i + 1}.jpg`),
  has_thumbnail: i === 0,
  revision: 1,
  content_type: 'image/jpeg',
 }));
 const pixel = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLbtAAAAABJRU5ErkJggg==', 'base64');
 await page.route('**/api/apps/storage/**', async route => {
  const url = new URL(route.request().url());
  if (url.pathname.includes('/ui/')) return route.continue();
  if (url.pathname.endsWith('/thumbnail')) {
   expect(url.searchParams.get('project_id')).toBe('p1');
   expect(url.searchParams.get('install_id')).toBe('42');
   return route.fulfill({body:pixel,contentType:'image/png'});
  }
  const limit = Number(url.searchParams.get('limit'));
  const offset = Number(url.searchParams.get('offset'));
  const sorted = url.searchParams.get('sort') === 'name_desc' ? [...files].reverse() : files;
  return route.fulfill({json:browse(sorted.slice(offset, offset + limit), [], offset, files.length)});
 });
 await page.setViewportSize({width:410,height:690});
 await page.goto('/');
 await expect(page.getByText('1–25 of 121 files', {exact:true})).toBeVisible();
 await expect(page.locator('tbody tr')).toHaveCount(25);
 const thumbnail = page.locator('img[loading="lazy"]').first();
 await expect.poll(() => thumbnail.evaluate((img:HTMLImageElement) => img.naturalWidth)).toBe(1);
 await page.getByRole('button',{name:'Next',exact:true}).click();
 await expect(page.getByText('26–50 of 121 files',{exact:true})).toBeVisible();
 await expect(page.getByRole('button',{name:'Page 2',exact:true})).toBeFocused();
 await page.getByRole('button',{name:'Page 5',exact:true}).click();
 await expect(page.getByText('101–121 of 121 files',{exact:true})).toBeVisible();
 await expect(page.locator('tbody tr')).toHaveCount(21);
 await expect(page.getByRole('button',{name:'Next',exact:true})).toBeDisabled();
 await page.getByRole('combobox',{name:'Rows per page'}).selectOption('50');
 await expect(page.getByText('1–50 of 121 files',{exact:true})).toBeVisible();
 await page.getByRole('button',{name:'Name',exact:true}).click();
 await expect(page.locator('tbody tr').first()).toContainText('Photo 121.jpg');
});

test('bulk selection spans pages, confirms deletion, and retains failed files', async ({page}) => {
 const largeID = '9007199254740993';
 let files = Array.from({length:53}, (_, i) => i === 25
  ? {...row(Number(largeID), 'Note 26.txt'), id_string:largeID}
  : row(i + 1, `Note ${i + 1}.txt`));
 const fileID = (file: typeof files[number]) => 'id_string' in file ? file.id_string : String(file.id);
 const requests: {ids: string[]; action: string; folder?: string; visibility?: string}[] = [];
 let failOnce = true;
 await page.route('**/api/apps/storage/**', async route => {
  const url = new URL(route.request().url());
  if (url.pathname.includes('/ui/')) return route.continue();
  if (url.pathname.endsWith('/files/bulk')) {
   const body = route.request().postDataJSON() as typeof requests[number];
   requests.push(body);
   const results = body.ids.map(id => {
    if (body.action === 'delete' && id === largeID && failOnce) {
     failOnce = false;
     return {id,error:'Temporary storage error'};
    }
    if (body.action === 'delete' || body.action === 'move') files = files.filter(file => fileID(file) !== id);
    if (body.action === 'visibility') files = files.map(file => fileID(file) === id ? {...file,visibility:body.visibility!} : file);
    return {id};
   });
   return route.fulfill({ json:{results} });
  }
  const limit = Number(url.searchParams.get('limit'));
  const requested = Number(url.searchParams.get('offset'));
  const offset = Math.min(requested, Math.floor(Math.max(0, files.length - 1) / limit) * limit);
  return route.fulfill({json:browse(files.slice(offset, offset + limit), [], offset, files.length)});
 });
 await page.goto('/');
 await expect(page.getByRole('button',{name:'Select files',exact:true})).toBeVisible();
 await expect(page.locator('.storage-check-cell')).toHaveCount(0);
 await page.getByRole('button',{name:'Select files',exact:true}).click();
 await page.getByRole('checkbox',{name:'Select all files on this page'}).check();
 await page.getByRole('button',{name:'Next',exact:true}).click();
 await page.getByRole('checkbox',{name:'Select Note 26.txt',exact:true}).check();
 await expect(page.getByText('26 selected',{exact:true})).toBeVisible();
 expect(await page.getByRole('checkbox',{name:'Select all files on this page'}).evaluate((input:HTMLInputElement) => input.indeterminate)).toBe(true);

 await page.getByRole('button',{name:'Delete selected',exact:true}).click();
 const deletion = page.getByRole('dialog',{name:'Delete files'});
 await expect(deletion.getByText('Permanently delete 26 files?',{exact:false})).toBeVisible();
 await deletion.getByRole('button',{name:'Cancel',exact:true}).click();
 expect(requests).toHaveLength(0);
 await page.getByRole('button',{name:'Delete selected',exact:true}).click();
 await deletion.getByRole('button',{name:'Delete files',exact:true}).click();
 await expect(page.getByText('25 files deleted · 1 could not be confirmed',{exact:true})).toBeVisible();
 await expect(page.getByText('1 selected',{exact:true})).toBeVisible();
 expect(requests[0].ids).toEqual([...Array.from({length:25},(_,i)=>String(i + 1)),largeID]);

 await page.getByRole('button',{name:'Delete selected',exact:true}).click();
 await deletion.getByRole('button',{name:'Delete files',exact:true}).click();
 await expect(page.getByText('1 file deleted',{exact:true})).toBeVisible();
 expect(requests[1].ids).toEqual([largeID]);

 await page.getByRole('button',{name:'Previous',exact:true}).click();
 await page.getByRole('checkbox',{name:'Select Note 27.txt',exact:true}).check();
 await page.getByRole('checkbox',{name:'Select Note 28.txt',exact:true}).check();
 await page.getByRole('button',{name:'Visibility',exact:true}).click();
 const visibility = page.getByRole('dialog',{name:'Change visibility'});
 await visibility.getByRole('combobox').selectOption('public');
 await visibility.getByRole('button',{name:'Change visibility',exact:true}).click();
 await expect(page.getByText('2 files set to public',{exact:true})).toBeVisible();
 expect(requests[2]).toMatchObject({ids:['27','28'],action:'visibility',visibility:'public'});

 await page.getByRole('checkbox',{name:'Select Note 27.txt',exact:true}).check();
 await page.getByRole('checkbox',{name:'Select Note 28.txt',exact:true}).check();
 await page.getByRole('button',{name:'Move',exact:true}).click();
 const move = page.getByRole('dialog',{name:'Move files'});
 await move.getByRole('textbox').fill('/archive/');
 await move.getByRole('button',{name:'Move files',exact:true}).click();
 await expect(page.getByText('2 files moved',{exact:true})).toBeVisible();
 expect(requests[3]).toMatchObject({ids:['27','28'],action:'move',folder:'/archive/'});

 await page.getByRole('button',{name:'Note 29.txt',exact:true}).click();
 await expect(page.getByText('1 selected',{exact:true})).toBeVisible();
 await expect(page.getByRole('checkbox',{name:'Select Note 29.txt',exact:true})).toBeChecked();
 await page.getByRole('button',{name:'Done selecting',exact:true}).click();
 await expect(page.locator('.storage-check-cell')).toHaveCount(0);
 await expect(page.getByRole('group',{name:'Bulk file actions'})).toHaveCount(0);
 await page.getByRole('button',{name:'Note 29.txt',exact:true}).click();
 await expect(page.getByRole('complementary',{name:'File details'})).toBeVisible();
});

test('card events use current file ID and every URL includes scope',async({page})=>{
 let second=0;
 await page.route('**/api/apps/storage/**',async route=>{if(new URL(route.request().url()).pathname.includes("/ui/"))return route.continue();const u=new URL(route.request().url());expect(u.searchParams.get('project_id')).toBe('p1');expect(u.searchParams.get('install_id')).toBe('42');const id=Number(u.pathname.split('/')[5]);if(id===2)second++;return route.fulfill({json:{file:row(id,id===2?(second>1?'updated.txt':'second.txt'):'first.txt')}})});
 await page.goto('/?card');await expect(page.getByText('first.txt',{exact:true})).toBeVisible();await page.evaluate(()=>{(window as any).selectCard(2)});await expect(page.getByText('second.txt',{exact:true})).toBeVisible();
 await page.evaluate(()=>{(window as any).fireStorageEvent({topic:'file.updated',data:{id:2}})});await expect(page.getByText('updated.txt',{exact:true})).toBeVisible();await expect(page.getByRole('link',{name:'Open'})).toHaveAttribute('href',/project_id=p1&install_id=42/);
});
test('resuming reuses verified parts after a transient failure',async({page})=>{
 let inits=0,firstPartWrites=0,fail=true;const parts:{n:number,size:number}[]=[];
 await page.route('**/api/apps/storage/**',async route=>{if(new URL(route.request().url()).pathname.includes("/ui/"))return route.continue();const req=route.request(),u=new URL(req.url());
 if(u.pathname.endsWith('/browse'))return route.fulfill({json:browse()});
 if(u.pathname.endsWith('/uploads')&&req.method()==='GET')return route.fulfill({json:{max_file_bytes:4*1024**3,max_pending_bytes:4*1024**3}});
 if(u.pathname.endsWith('/uploads')){inits++;return route.fulfill({json:{upload_id:'00000000000000000000000001',part_size:5*1024*1024,max_parallel:1,max_parts:100}})}
 if(u.pathname.includes('/parts/')){const n=Number(u.pathname.split('/').at(-1));if(n===1)firstPartWrites++;if(n===2&&fail)return route.fulfill({status:503,body:'temporary'});const size=req.postDataBuffer()!.length;parts.push({n,size});return route.fulfill({json:{size}})}
 if(u.pathname.endsWith('/complete'))return route.fulfill({json:{file:row(7,'large.bin')}});
 return route.fulfill({json:{declared_size:30*1024*1024,parts}});
 });
 await page.goto('/');
 const run=()=>page.evaluate(async()=>{const f=(window as any).retryFile ||= new File([new Uint8Array(30*1024*1024)],'large.bin',{type:'application/octet-stream'});try{return await (window as any).uploadResumable(f,{projectId:'p1',installId:42,parallel:1})}catch(e){return {error:String(e)}}});
 const first=await run();expect(first.error).toContain('failed');fail=false;const second=await run();expect(second.id).toBe(7);expect(inits).toBe(1);expect(firstPartWrites).toBe(1);
});

test('oversized pending allowance fails before reading a large file',async({page})=>{
 let posts=0;
 await page.route('**/api/apps/storage/**',async route=>{
  const r=route.request(),u=new URL(r.url());if(u.pathname.includes('/ui/'))return route.continue();
  if(r.method()==='POST')posts++;
  if(u.pathname.endsWith('/uploads'))return route.fulfill({json:{max_file_bytes:4*1024**3,max_pending_bytes:1024**3}});
  return route.fulfill({json:browse()});
 });
 await page.goto('/');await expect(page.getByRole('button',{name:'+ Folder',exact:true})).toBeVisible();
 const result=await page.evaluate(async()=>{
  let read=false;const file={name:'large.bin',size:3*1024**3,type:'application/octet-stream',stream(){read=true;throw Error('File should not be read')}};
  try{await (window as any).uploadResumable(file,{projectId:'p1',installId:42});return {error:'accepted',read}}
  catch(e){return {error:String(e),read}}
 });
 expect(result.error).toContain('pending-upload allowance (1024 MiB)');expect(result.read).toBe(false);expect(posts).toBe(0);
});

test('shipped panel starts large uploads without reading the file first',async({page})=>{
 await page.addInitScript(()=>{File.prototype.stream=function(){throw Error('Unexpected preparation read')};File.prototype.arrayBuffer=async function(){throw Error('Unexpected whole-file read')};});
 let posts=0;
 await page.route('**/api/apps/storage/**',async route=>{
  const r=route.request(),u=new URL(r.url());if(u.pathname.includes('/ui/'))return route.continue();
  if(u.pathname.endsWith('/uploads')){
   if(r.method()==='GET')return route.fulfill({json:{max_file_bytes:4*1024**3,max_pending_bytes:4*1024**3}});
   posts++;expect(r.postDataJSON().sha256).toBeUndefined();expect(r.postDataJSON().direct).toBe(true);
   return route.fulfill({json:{was_existing:true,file:row(8,'immediate.bin')}});
  }
  return route.fulfill({json:browse()});
 });
 await page.goto('/');await (await openUploads(page)).locator('input[type=file]').setInputFiles({name:'immediate.bin',mimeType:'application/octet-stream',buffer:Buffer.alloc(26*1024*1024)});
 await expect.poll(()=>posts).toBe(1);await expect(page.getByText('Uploaded',{exact:true})).toBeVisible();
 await expect(page.getByText(/Preparing file/)).toHaveCount(0);
});

test('2 GiB upload uses parallel direct parts, retries with fresh signatures, and sends no bytes through Apteva',async({page})=>{
 let active=0,peak=0,bytes=0,attempts=0,signs=0,complete=0;
 await page.route('https://bucket.example/**',async route=>{
  expect(route.request().method()).toBe('PUT');expect(route.request().headers().cookie).toBeUndefined();
  active++;peak=Math.max(peak,active);attempts++;const attempt=attempts;
  await new Promise(r=>setTimeout(r,20));active--;
  if(attempt===1)return route.fulfill({status:503,body:'temporary'});
  bytes+=route.request().postDataBuffer()!.length;
  return route.fulfill({status:200,headers:{'Access-Control-Allow-Origin':'*'}});
 });
 await page.route('**/api/apps/storage/**',async route=>{
  const r=route.request(),u=new URL(r.url());if(u.pathname.includes('/ui/'))return route.continue();
  expect(r.method()).not.toBe('PUT');
  if(u.pathname.endsWith('/uploads'))return route.fulfill({json:r.method()==='GET'?{max_file_bytes:5*1024**3,max_pending_bytes:5*1024**3}:{upload_id:'DIRECT0001',mode:'s3_multipart',part_size:16*1024**2,max_parallel:4,max_parts:10000}});
  if(u.pathname.includes('/parts/')){signs++;return route.fulfill({json:{url:'https://bucket.example/'+u.pathname.split('/').at(-1),headers:{}}})}
  if(u.pathname.endsWith('/complete')){complete++;return route.fulfill({json:{file:row(9,'video.mp4')}})}
  return route.fulfill({json:browse()});
 });
 await page.goto('/');
 const result=await page.evaluate(async()=>{
  // A 2 GiB descriptor exercises all 128 slices without allocating a 2 GiB
  // fixture. Smaller payloads keep intercepted browser traffic bounded.
  const slices:number[]=[];
  const file={name:'video.mp4',type:'video/mp4',size:2*1024**3,stream(){throw Error('whole-file read')},arrayBuffer(){throw Error('whole-file read')},slice(start:number,end:number){slices.push(end-start);return new Blob([new Uint8Array(1024)])}};
  const out=await (window as any).uploadResumable(file,{projectId:'p1',installId:42});return {out,slices};
 });
 expect(result.out.id).toBe(9);expect(result.slices.length).toBeGreaterThanOrEqual(128);expect(result.slices.every((n:number)=>n===16*1024**2)).toBe(true);
 expect(peak).toBeGreaterThan(1);expect(peak).toBeLessThanOrEqual(4);expect(complete).toBe(1);expect(bytes).toBe(128*1024);expect(signs).toBe(129);
});

test('parallel parts report aggregate bytes while PUTs are still in flight',async({page})=>{
 await page.route('**/api/apps/storage/**',async route=>{
  const r=route.request(),u=new URL(r.url());if(u.pathname.includes('/ui/'))return route.continue();
  if(u.pathname.endsWith('/uploads'))return route.fulfill({json:r.method()==='GET'?{max_file_bytes:5*1024**3,max_pending_bytes:5*1024**3}:{upload_id:'LIVEPROGRESS',mode:'s3_multipart',part_size:16*1024**2,max_parallel:2,max_parts:10000}});
  if(u.pathname.includes('/parts/'))return route.fulfill({json:{url:'https://bucket.example/'+u.pathname.split('/').at(-1),headers:{}}});
  if(u.pathname.endsWith('/complete'))return route.fulfill({json:{file:row(10,'progress.bin')}});
  return route.fulfill({json:browse()});
 });
 await page.goto('/');
 const values=await page.evaluate(async()=>{
  const OriginalXHR=window.XMLHttpRequest;
  class ProgressXHR {
   upload:{onprogress:((event:{loaded:number})=>void)|null}={onprogress:null};
   status=200;responseText='';withCredentials=false;
   onload:(()=>void)|null=null;onerror:(()=>void)|null=null;onabort:(()=>void)|null=null;
   open(){}setRequestHeader(){}
   send(body:Blob){
    setTimeout(()=>this.upload.onprogress?.({loaded:body.size/4}),120);
    setTimeout(()=>this.upload.onprogress?.({loaded:body.size}),240);
    setTimeout(()=>this.onload?.(),260);
   }
   abort(){this.onabort?.()}
  }
  (window as any).XMLHttpRequest=ProgressXHR;
  const progress:number[]=[];
  try{
   const file=new File([new Uint8Array(32*1024**2)],'progress.bin',{type:'application/octet-stream'});
   await (window as any).uploadResumable(file,{projectId:'p1',installId:42,onProgress:(bytes:number)=>progress.push(bytes)});
   return progress;
  }finally{window.XMLHttpRequest=OriginalXHR}
 });
 expect(values.at(-1)).toBe(32*1024**2);
 expect(values.some(value=>value>0&&value<32*1024**2&&value%(16*1024**2)!==0)).toBe(true);
});

test('small uploads show live progress, speed, and estimated time remaining',async({page})=>{
 await page.route('**/api/apps/storage/**',async route=>{
  const u=new URL(route.request().url());if(u.pathname.includes('/ui/'))return route.continue();
  return route.fulfill({json:browse()});
 });
 await page.goto('/');
 await page.evaluate(()=>{
  class ProgressXHR {
   upload:{onprogress:((event:{loaded:number,total:number})=>void)|null}={onprogress:null};
   status=200;responseText=JSON.stringify({id:14,name:'small.bin',folder:'/',size_bytes:4*1024**2,content_type:'application/octet-stream',sha256:'',visibility:'private'});withCredentials=false;
   onload:(()=>void)|null=null;onerror:(()=>void)|null=null;onabort:(()=>void)|null=null;
   open(){}setRequestHeader(){}
   send(){
    setTimeout(()=>this.upload.onprogress?.({loaded:25,total:100}),250);
    setTimeout(()=>this.upload.onprogress?.({loaded:50,total:100}),900);
    setTimeout(()=>this.onload?.(),2600);
   }
   abort(){this.onabort?.()}
  }
  (window as any).XMLHttpRequest=ProgressXHR;
 });
 await (await openUploads(page)).locator('input[type=file]').setInputFiles({name:'small.bin',mimeType:'application/octet-stream',buffer:Buffer.alloc(4*1024**2)});
 await expect(page.getByText(/\/s · ~.* left/)).toBeVisible({timeout:3000});
 await expect(page.getByText('Uploaded',{exact:true})).toBeVisible({timeout:4000});
});

test('real 2 GiB body streams directly to a cross-origin backend',async({page,request})=>{
 test.setTimeout(120000);
 const id='STREAMREAL2G';
 await page.goto('/');
 const directory=mkdtempSync(join(tmpdir(),'storage-2g-'));
 const path=join(directory,'real-2g.mp4');const fd=openSync(path,'w');ftruncateSync(fd,2*1024**3);closeSync(fd);
 const start=Date.now();
 try{
  await page.evaluate(()=>{File.prototype.stream=function(){throw Error('whole-file read')};File.prototype.arrayBuffer=async function(){throw Error('whole-file read')};});
  await (await openUploads(page)).locator('input[type=file]').setInputFiles(path);
  await expect(page.getByText('Uploaded',{exact:true})).toBeVisible({timeout:100000});
 }finally{rmSync(directory,{recursive:true,force:true})}
 const elapsed=Date.now()-start;
 const stats=await (await request.get(`http://127.0.0.1:19181/${id}`)).json();
 expect(stats.bytes).toBe(2*1024**3);expect(stats.parts).toBe(128);expect(stats.peak).toBeGreaterThan(1);expect(stats.peak).toBeLessThanOrEqual(4);
 expect(stats.apiBytes).toBeLessThan(2048);
 console.log(`2 GiB direct transfer: ${elapsed} ms; ${stats.parts} parts; peak concurrency ${stats.peak}; Apteva API bytes ${stats.apiBytes}`);
});

for (const initialRelay of [false,true]) test(`multipart ${initialRelay?'starts with relay':'switches to relay without restarting completed parts'}`,async({page})=>{
 let inits=0,signs=0,complete=0;const relayed:number[]=[];
 await page.route('https://bucket.example/**',async route=>{
  if(route.request().url().endsWith('/1'))return route.fulfill({status:200});
  return route.abort('failed');
 });
 await page.route('**/api/apps/storage/**',async route=>{
  const r=route.request(),u=new URL(r.url());if(u.pathname.includes('/ui/'))return route.continue();
  if(u.pathname.endsWith('/uploads')){
   if(r.method()==='GET')return route.fulfill({json:{max_file_bytes:5*1024**3,max_pending_bytes:5*1024**3}});
   inits++;return route.fulfill({json:{upload_id:'SAMESESSION',mode:initialRelay?'s3_relay':'s3_multipart',relay_supported:true,part_size:16*1024**2,max_parallel:1}});
  }
  if(u.pathname.includes('/parts/')){
   expect(u.pathname).toContain('/SAMESESSION/');const n=Number(u.pathname.split('/').at(-1));
   if(r.method()==='GET'){signs++;return route.fulfill({json:{url:'https://bucket.example/'+n,headers:{}}})}
   relayed.push(n);return route.fulfill({json:{size:r.postDataBuffer()!.length}});
  }
  if(u.pathname.endsWith('/complete')){complete++;return route.fulfill({json:{file:row(12,'fallback.mp4')}})}
  return route.fulfill({json:browse()});
 });
 await page.goto('/');
 const result=await page.evaluate(async()=>{
  const phases:string[]=[];const file={name:'fallback.mp4',type:'video/mp4',size:64*1024**2,stream(){throw Error('preparation')},arrayBuffer(){throw Error('preparation')},slice(){return new Blob([new Uint8Array(1024)])}};
  const out=await (window as any).uploadResumable(file,{projectId:'p1',installId:42,onPhase:(p:string)=>phases.push(p)});return {out,phases};
 });
 expect(result.out.id).toBe(12);expect(inits).toBe(1);expect(complete).toBe(1);expect(signs).toBe(initialRelay?0:2);expect(relayed).toEqual(initialRelay?[1,2,3,4]:[2,3,4]);expect(result.phases).toEqual(['checking','uploading','finalizing']);
});

test('cancelling a direct upload does not start the relay',async({page})=>{
 let relays=0,aborts=0;
 await page.route('https://bucket.example/**',async route=>{await new Promise(r=>setTimeout(r,200));await route.abort('failed').catch(()=>{})});
 await page.route('**/api/apps/storage/**',async route=>{
  const r=route.request(),u=new URL(r.url());if(u.pathname.includes('/ui/'))return route.continue();
  if(r.method()==='PUT'){relays++;return route.fulfill({status:500})}
  if(r.method()==='DELETE'){aborts++;return route.fulfill({json:{ok:true}})}
  if(u.pathname.endsWith('/uploads'))return route.fulfill({json:r.method()==='GET'?{max_file_bytes:5*1024**3,max_pending_bytes:5*1024**3}:{upload_id:'CANCELS3',mode:'s3_multipart',relay_supported:true,part_size:16*1024**2,max_parallel:1}});
  if(u.pathname.includes('/parts/'))return route.fulfill({json:{url:'https://bucket.example/cancel',headers:{}}});
  return route.fulfill({json:browse()});
 });
 await page.goto('/');
 const result=await page.evaluate(async()=>{
  const controller=new AbortController();setTimeout(()=>controller.abort(),50);
  const file={name:'cancel.mp4',type:'video/mp4',size:32*1024**2,slice(){return new Blob([new Uint8Array(1024)])}};
  try{await (window as any).uploadResumable(file,{projectId:'p1',installId:42,signal:controller.signal});return 'unexpected success'}catch(e){return (e as Error).name}
 });
 expect(result).toBe('AbortError');expect(relays).toBe(0);expect(aborts).toBe(1);
});

for(const scenario of ['cors-denied','auto-cors','browser-denied','csp-unapproved','csp-stale']) test(`real 2 GiB through Go and S3: ${scenario}`,async({page,request})=>{
 test.skip(!process.env.STORAGE_TEST_BACKEND,'requires optional local Go/S3 fixture');
 test.setTimeout(120000);
 const backend=process.env.STORAGE_TEST_BACKEND!;
 await request.post(backend+'/__scenario?name='+scenario);
 await request.post('/__go?enabled=true');
 const directory=mkdtempSync(join(tmpdir(),'storage-go-2g-'));
 const path=join(directory,'real-2g.mp4');const fd=openSync(path,'w');ftruncateSync(fd,2*1024**3);closeSync(fd);
 const start=Date.now();
 try{
  await page.goto('/');
  await page.evaluate(()=>{File.prototype.stream=function(){throw Error('whole-file preparation')};File.prototype.arrayBuffer=async function(){throw Error('whole-file preparation')};});
  await (await openUploads(page)).locator('input[type=file]').setInputFiles(path);
  await expect(page.getByText('Uploaded',{exact:true})).toBeVisible({timeout:100000});
  await expect(page.getByText(/Preparing file/)).toHaveCount(0);
  const stats=await (await request.get(backend+'/__stats')).json();
  expect(stats.bytes).toBe(2*1024**3);expect(stats.parts).toBe(128);expect(stats.peak).toBeGreaterThan(1);expect(stats.peak).toBeLessThanOrEqual(4);
  expect(stats.apiBytes).toBe(scenario==='auto-cors'?0:2*1024**3);
  expect(stats.corsWrites).toBe(scenario==='auto-cors'||scenario==='csp-stale'?1:0);expect(stats.events).toBe(1);expect(stats.scratchBytes).toBe(0);
  console.log(`2 GiB Go/S3 ${scenario}: ${Date.now()-start} ms; ${JSON.stringify(stats)}`);
  if(scenario==='csp-stale'){
   const probe=stats.origin+'/__browser-probe';
   const before=await page.evaluate(async(url)=>{try{await fetch(url);return 'allowed'}catch(e){return (e as Error).name}},probe);
   expect(before).toBe('TypeError');
   await page.reload();
   const after=await page.evaluate(async(url)=>(await fetch(url)).status,probe);
   expect(after).toBe(200);
  }
 }finally{rmSync(directory,{recursive:true,force:true});await request.post('/__go?enabled=false')}
});

test('relay retries are bounded after a direct network failure',async({page})=>{
 let relays=0,direct=0,complete=0;
 await page.route('https://bucket.example/**',async route=>{direct++;return route.abort('failed')});
 await page.route('**/api/apps/storage/**',async route=>{
  const r=route.request(),u=new URL(r.url());if(u.pathname.includes('/ui/'))return route.continue();
  if(r.method()==='PUT'){relays++;return route.fulfill({status:502,body:'provider unavailable'})}
  if(u.pathname.endsWith('/uploads'))return route.fulfill({json:r.method()==='GET'?{max_file_bytes:5*1024**3,max_pending_bytes:5*1024**3}:{upload_id:'RETRYBOUND',mode:'s3_multipart',relay_supported:true,part_size:16*1024**2,max_parallel:1}});
  if(u.pathname.includes('/parts/'))return route.fulfill({json:{url:'https://bucket.example/failure',headers:{}}});
  if(u.pathname.endsWith('/complete'))complete++;
  return route.fulfill({json:browse()});
 });
 await page.goto('/');
 const result=await page.evaluate(async()=>{
  const file={name:'failure.mp4',type:'video/mp4',size:32*1024**2,slice(){return new Blob([new Uint8Array(1024)])}};
  try{await (window as any).uploadResumable(file,{projectId:'p1',installId:42});return 'unexpected success'}catch(e){return String(e)}
 });
 expect(result).toContain('failed after 5 attempts');expect(direct).toBe(1);expect(relays).toBe(5);expect(complete).toBe(0);
});
