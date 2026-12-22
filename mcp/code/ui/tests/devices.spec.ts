import {readFileSync} from 'node:fs';
import {resolve} from 'node:path';
import {test,expect,type Page} from '@playwright/test';

// Mobile runs against a scripted backend: choosing a device, the real device
// name, and the live screen fed with real JPEG and H.264 bytes.
const fixture=(name:string)=>readFileSync(resolve(__dirname,'fixtures',name));

// One message per frame, as Simulator sends them. A frame starts at its SPS or
// at a slice that does not follow parameter sets.
function accessUnits(data:Buffer){
 const starts:number[]=[];
 for(let i=0;i+4<data.length;i++)if(data[i]===0&&data[i+1]===0&&(data[i+2]===1||(data[i+2]===0&&data[i+3]===1))){starts.push(i);i+=3;}
 const units:Buffer[]=[];let current:Buffer[]=[];
 starts.forEach((start,i)=>{
  const raw=data.subarray(start,starts[i+1]??data.length);
  const nal=raw.subarray(raw[2]===1?3:4);
  current.push(Buffer.from([0,0,0,1]),nal);
  if((nal[0]&31)===1||(nal[0]&31)===5){units.push(Buffer.concat(current));current=[];}
 });
 return units;
}

const catalog=[{platform:'ios',host_id:8,missing_families:['vision'],devices:[
 {family:'iphone',device_type:'iPhone-17-Pro',name:'iPhone 17 Pro',runtimes:[{id:'iOS-27-3',name:'iOS 27.3'},{id:'iOS-26-5',name:'iOS 26.5'}]},
 {family:'watch',device_type:'Apple-Watch-Series-11-46mm',name:'Apple Watch Series 11 (46mm)',runtimes:[{id:'watchOS-27-3',name:'watchOS 27.3'}]},
]}];

async function open(page:Page,opts:{platform?:string;run?:any;streamError?:string}={}){
 const calls:Array<{method:string;path:string;body:any}>=[];const sent:any[]=[];
 let selected:any=null,run:any=opts.run??null;
 await page.routeWebSocket('**/stream/**',ws=>{
  ws.onMessage(message=>sent.push(JSON.parse(String(message))));
  const ios=opts.platform!=='android';
  ws.send(JSON.stringify({type:'meta',platform:opts.platform??'ios',width:ios?300:360,height:ios?650:780,codec:ios?'jpeg':'h264'}));
  for(const frame of ios?[fixture('screen.jpg')]:accessUnits(fixture('screen.h264')))ws.send(frame);
 });
 await page.route('**/api/**',async route=>{
  const req=route.request(),path=new URL(req.url()).pathname,method=req.method();
  if(method!=='GET')calls.push({method,path,body:req.postDataJSON()});
  let json:any={};
  if(path==='/api/auth/me')json={user_id:1,email:'test@example.invalid'};
  else if(path.endsWith('/repos'))json={repositories:[{id:1,slug:'app',name:'Mobile app',framework:'blank'}]};
  else if(path.endsWith('/tree'))json={files:[]};
  else if(path.endsWith('/git/status'))json={git_backed:false,changes:[]};
  else if(path.endsWith('/dev/devices'))json={platforms:catalog};
  else if(path.endsWith('/dev/device')){if(method==='PUT'){const body=req.postDataJSON();selected=body.device_type?{platform:'ios',...body}:null;}json={platform:opts.platform??'ios',selected};}
  else if(path.endsWith('/dev/execution'))json={enabled:false,source:'default',requires_local_execution:false};
  else if(path.endsWith('/dev/start')){run={id:1,status:'live',runner:'simulator',framework:'ios',sim_id:'s1',started_at:new Date().toISOString(),device_name:selected?.name||'iPhone 16e',device_family:'iphone'};json={dev_run:run};}
  else if(path.endsWith('/dev/stream')){if(opts.streamError){await route.fulfill({status:502,body:opts.streamError});return;}json={stream_url:'ws://127.0.0.1:5389/stream/s1?t=fresh'};}
  else if(path.endsWith('/dev/status'))json={dev_run:run};
  else if(path.endsWith('/issues'))json={issues:[],total:0};
  await route.fulfill({json});
 });
 await page.goto('/');
 await page.getByText('Mobile app',{exact:true}).click();
 return {calls,sent};
}

// A decoded test picture has many colours; an undrawn canvas has one.
const colours=(page:Page)=>page.locator('canvas').evaluate((c:HTMLCanvasElement)=>{
 const d=c.getContext('2d')!.getImageData(0,0,c.width,c.height).data,set=new Set<string>();
 for(let i=0;i<d.length;i+=4*97)set.add(`${d[i]>>5},${d[i+1]>>5},${d[i+2]>>5}`);
 return set.size;
});

test('choose a device, run on it and see its screen',async({page})=>{
 const {calls,sent}=await open(page);
 await page.getByRole('button',{name:'Device: Default'}).click();
 await page.getByLabel('System version for iPhone 17 Pro').selectOption('iOS-26-5');
 await page.getByRole('button',{name:'Use iPhone 17 Pro, iOS 26.5'}).click();
 expect(calls.find(c=>c.path.endsWith('/dev/device'))?.body).toEqual({device_type:'iPhone-17-Pro',image:'iOS-26-5',name:'iPhone 17 Pro, iOS 26.5'});
 await expect(page.getByRole('button',{name:'Device: iPhone 17 Pro, iOS 26.5'})).toBeVisible();
 await page.getByRole('button',{name:'Run',exact:true}).click();
 await expect(page.getByText('Running on iPhone 17 Pro, iOS 26.5')).toBeVisible();
 await expect.poll(()=>colours(page)).toBeGreaterThan(5);
 await expect(page.getByRole('button',{name:'Back',exact:true})).toHaveCount(0);
 await page.locator('canvas').click({position:{x:50,y:50}});
 await expect.poll(()=>sent.find(m=>m.kind==='tap')).toBeTruthy();
});

test('the choice can go back to the default',async({page})=>{
 await open(page);
 await page.getByRole('button',{name:'Device: Default'}).click();
 await page.getByRole('button',{name:'Watch',exact:true}).click();
 await page.getByRole('button',{name:/^Use Apple Watch/}).click();
 await page.getByRole('button',{name:/^Device: Apple Watch/}).click();
 await page.getByRole('button',{name:'Use default'}).click();
 await expect(page.getByRole('button',{name:'Device: Default'})).toBeVisible();
});

test('an Android H.264 stream draws',async({page})=>{
 await open(page,{platform:'android',run:{id:1,status:'live',runner:'simulator',framework:'android',sim_id:'s1',started_at:new Date().toISOString(),device_name:'Pixel 8',device_family:'android'}});
 await expect(page.getByText('Running on Pixel 8')).toBeVisible();
 await expect.poll(()=>colours(page)).toBeGreaterThan(5);
 await expect(page.getByRole('button',{name:'Recents'})).toBeVisible();
});

test('a stopped device explains itself and can be retried',async({page})=>{
 await open(page,{streamError:'sim not booted',run:{id:1,status:'live',runner:'simulator',framework:'ios',sim_id:'s1',started_at:new Date().toISOString()}});
 await expect(page.getByText(/Could not open the device screen: .*sim not booted/)).toBeVisible();
 await expect(page.getByRole('button',{name:'Try again'})).toBeVisible();
});

test('repositories that are not mobile have no device button',async({page})=>{
 await open(page,{platform:''});
 await expect(page.getByRole('button',{name:'Run',exact:true})).toBeVisible();
 await expect(page.getByRole('button',{name:/^Device:/})).toHaveCount(0);
});
