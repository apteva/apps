import {correlatedInit,correlatedFailure} from "./telemetry";
import type { AppHandle } from '@apteva/web-sdk';

export type TelephonyRuntimeMode = 'auto' | 'proxy' | 'direct';
interface RuntimeInfo {
  managed?: boolean;
  browser_api_base?: string;
  browser_media_base?: string;
  browser_signaling_base?: string;
  generation?: number;
}
export interface BrowserCredential {
  token: string;
  /** Unix seconds on the issuer's clock. */
  expires_at: number;
  endpoint: string;
  /** Seconds of validity left when it was issued. Preferred over expires_at,
   * which this computer's clock may be too wrong to interpret. */
  expires_in?: number;
}

export interface DirectTelephonyConnection {
 /** HTTPS base including /runtime-browser. */
 baseURL: string;
 /** Issues a short-lived credential for the current user, installation and origin. */
 credentialProvider: () => Promise<BrowserCredential>;
}

function browserBase(raw: string): URL {
  const base = new URL(raw);
  const loopback = ['localhost', '127.0.0.1', '[::1]'].includes(base.hostname);
  if (base.username || base.password || base.search || base.hash ||
      base.protocol !== 'https:' && !(base.protocol === 'http:' && loopback) ||
      !base.pathname.endsWith('/runtime-browser')) {
    throw new Error('Invalid managed Telephony browser endpoint');
  }
  return base;
}
function requestPath(path: string): void {
  if (!path.startsWith('/') || path.startsWith('//') || path.includes('..') || path.includes('\\')) {
    throw new Error('Invalid Telephony request path');
  }
}
function retryPause(signal: AbortSignal, ms: number): Promise<void> {
  return new Promise(resolve => {
    const finish = () => { clearTimeout(timer); signal.removeEventListener('abort', finish); resolve(); };
    const timer = setTimeout(finish, ms);
    signal.addEventListener('abort', finish, { once: true });
    if (signal.aborted) finish();
  });
}

// Browser credentials live five minutes. A grant just issued is valid now, so an
// expiry that looks past or far away means this computer's clock is wrong.
const CREDENTIAL_MS = 300000, UNKNOWN_CLOCK_MS = 60000;
interface HeldCredential { value: BrowserCredential; lifetime: number; receivedAt: number; receivedWall: number }
function credentialLifetime(grant: BrowserCredential): number {
  if (Number.isFinite(grant.expires_in) && grant.expires_in! > 0) return Math.min(grant.expires_in! * 1000, 3600000);
  const left = grant.expires_at * 1000 - Date.now();
  return left > 360000 ? UNKNOWN_CLOCK_MS : Math.max(UNKNOWN_CLOCK_MS, Math.min(left, CREDENTIAL_MS));
}
/** Age since receipt, never the wall time itself. The wall difference also
 * counts time asleep, when a browser's monotonic clock may stand still. */
function credentialUsable(held: HeldCredential): boolean {
  const age = Math.max(performance.now() - held.receivedAt, Date.now() - held.receivedWall);
  return held.lifetime - age > Math.min(30000, held.lifetime / 2);
}
// Renewing a lease changes nothing else, so it alone may be sent twice.
const RENEWAL_PATH = /\/softphone\/(?:listen-|coach-)?renew\//;

/** The proxy is the discovery/credential issuer boundary. Only scoped browser
 * credentials reach the backend; host auth headers are never copied there. */
export class RuntimeTelephonyTransport {
  private info?: RuntimeInfo;
  private discovery?: Promise<void>;
  private credential?: HeldCredential;
  private issuing?: Promise<BrowserCredential>;
  private proxyOnly = false;

  constructor(private proxy: AppHandle, private mode: TelephonyRuntimeMode = 'auto',
              private fetchImpl: typeof fetch = globalThis.fetch, private direct?: DirectTelephonyConnection) { this.fetchImpl = fetchImpl.bind(globalThis); }

  get directBase(): string | undefined { return this.info?.browser_api_base; }

  async prepare(): Promise<void> {
    if (this.mode === 'proxy' || this.mode === 'auto' && typeof location === 'undefined') return;
    if(this.direct){browserBase(this.direct.baseURL);this.info={managed:true,browser_api_base:this.direct.baseURL};return}
    if (this.discovery) return this.discovery;
    this.discovery = (async () => {
      let info: RuntimeInfo;
      try {
        info = await this.proxy.get<RuntimeInfo>('/runtime-endpoints');
      } catch (e) {
        if (this.mode === 'direct' || ![404, 405].includes((e as { status?: number }).status ?? 0)) throw e;
        this.proxyOnly = true;
        return;
      }
      if (!info?.managed || !info.browser_api_base) {
        this.proxyOnly = true;
        if (this.mode === 'direct') throw new Error('Direct Telephony deployment unavailable');
        return;
      }
      browserBase(info.browser_api_base);
      if (info.browser_media_base) browserBase(info.browser_media_base);
      if (info.browser_signaling_base) browserBase(info.browser_signaling_base);
      const gateway = new URL(this.proxy.mcpURL(), typeof location === 'undefined' ? undefined : location.href);
      if (!['https:', 'http:'].includes(gateway.protocol)) throw new Error('Invalid Telephony management gateway');
      this.info = info;
    })();
    try { await this.discovery; } catch (e) { this.discovery = undefined; throw e; }
  }

  private async grant(): Promise<BrowserCredential> {
    if (this.credential && credentialUsable(this.credential)) return this.credential.value;
    if (this.issuing) return this.issuing;
    const origin = typeof location === 'undefined' ? new URL(this.proxy.mcpURL()).origin : location.origin;
    this.issuing = (async () => {
      const grant = this.direct ? await this.direct.credentialProvider() : await this.proxy.post<BrowserCredential>('/runtime-browser-bootstrap', { origin });
      if (!grant || typeof grant.token !== 'string' || !grant.token || grant.token.length > 4096 ||
          !Number.isSafeInteger(grant.expires_at) || grant.expires_at <= 0 || grant.endpoint !== this.directBase) {
        throw new Error('Invalid managed browser credential');
      }
      this.credential = { value: grant, lifetime: credentialLifetime(grant), receivedAt: performance.now(), receivedWall: Date.now() };
      return grant;
    })();
    try { return await this.issuing; } finally { this.issuing = undefined; }
  }

  private refuse(grant: BrowserCredential) { if (this.credential?.value === grant) this.credential = undefined; }

  async request<R>(method: string, path: string, body?: unknown, init?: RequestInit): Promise<R> {
    init=correlatedInit(init);
    const proxyRequest=()=>{const result=method==='GET'?this.proxy.get<R>(path,init):this.proxy.post<R>(path,body,init);return result.catch(error=>{throw correlatedFailure(error,init)})};
    // Preserve request initiation order on legacy/local paths. An extra await
    // here changes cancellation and recovery ordering for existing clients.
    if (this.mode !== 'direct' && !this.direct || this.proxyOnly) {
      return proxyRequest();
    }
    await this.prepare();
    if (!this.directBase) return proxyRequest();
    return this.requestDirect<R>(method, path, body, init).catch(error=>{throw correlatedFailure(error,init)});
  }

  private async requestDirect<R>(method: string, path: string, body?: unknown, init?: RequestInit, again = false): Promise<R> {
    init=correlatedInit(init);
    requestPath(path);
    init?.signal?.throwIfAborted();
    const held = this.credential?.value, grant = await this.grant(), url = new URL(this.directBase + path);
    init?.signal?.throwIfAborted();
    if (this.proxy.projectId) url.searchParams.set('project_id', this.proxy.projectId);
    const headers = new Headers(init?.headers);
    headers.set('Authorization', 'Bearer ' + grant.token);
    headers.set('Content-Type', 'application/json');
    const response = await this.fetchImpl(url, { ...init, method, headers,
      body: body === undefined ? undefined : JSON.stringify(body), credentials: 'omit', redirect: 'error' });
    if (!response.ok) {
      if (response.status === 403) this.refuse(grant);
      // A credential kept from earlier may have been refused, not this media
      // session. Ask again with a new one; a second refusal is a real one.
      if (response.status === 403 && !again && grant === held && RENEWAL_PATH.test(path)) return this.requestDirect<R>(method, path, body, init, true);
      const refusal = (await response.text()).slice(0, 65536);
      throw correlatedFailure(Object.assign(new Error(`Telephony HTTP ${response.status}`), { status: response.status, body: refusal }),init,response.headers.get("X-Request-ID")??undefined);
    }
    try{return await response.json() as R;}catch(error){throw correlatedFailure(Object.assign(new Error("Invalid Telephony JSON response"),{category:"invalid_response",status:response.status}),init,response.headers.get("X-Request-ID")??undefined);}
  }

  /** Create and renew a media session on the same remote ingress that will
   * authorize its socket. Ordinary dashboard requests stay on the gateway. */
  requestMedia<R>(path: string, body?: unknown, init?: RequestInit): Promise<R> {
    init=correlatedInit(init);
    const send = () => {
      init?.signal?.throwIfAborted();
      return this.directBase && !this.proxyOnly
        ? this.requestDirect<R>('POST', path, body, init).catch(error=>{throw correlatedFailure(error,init)})
        : this.request<R>('POST', path, body, init);
    };
    if (this.mode === 'auto' && typeof location !== 'undefined' && !this.proxyOnly)
      return this.prepare().then(send);
    return send();
  }

  mediaURL(proxyURL: URL, transport?: string): URL {
    if (!this.directBase) return proxyURL;
    const marker = `/api/apps/telephony/_install/${this.proxy.installId}/`;
    const at = proxyURL.pathname.indexOf(marker);
    if (at < 0) throw new Error('Invalid Telephony media endpoint');
    const base = transport === 'webrtc' || transport === 'auto' ? this.info?.browser_signaling_base : this.info?.browser_media_base;
    const url = new URL((base || this.directBase) + proxyURL.pathname.slice(at + marker.length - 1));
    url.search = proxyURL.search;
    return url;
  }

  subscribe<E>(path: string, onEvent: (event: E) => void,
               opts?: { signal?: AbortSignal; onOpen?:()=>void; onError?: (e: unknown) => void }): { close(): void } {
    if (this.mode !== 'direct' && !this.direct || this.proxyOnly) return this.proxy.subscribe(path, onEvent, opts);
    const controller = new AbortController();
    let fallback: { close(): void } | undefined;
    const close = () => { controller.abort(); fallback?.close(); opts?.signal?.removeEventListener('abort', close); };
    opts?.signal?.addEventListener('abort', close, { once: true });
    if (opts?.signal?.aborted) close();
    void (async () => {
      try {
        await this.prepare();
        if (controller.signal.aborted) return;
        if (!this.directBase) { fallback = this.proxy.subscribe(path, onEvent, opts); return; }
        requestPath(path);
        let backoff = 500;
        while (!controller.signal.aborted) {
          try {
            const grant = await this.grant(), url = new URL(this.directBase + path);
            if (this.proxy.projectId) url.searchParams.set('project_id', this.proxy.projectId);
            const response = await this.fetchImpl(url, { headers: { Authorization: 'Bearer ' + grant.token, Accept: 'text/event-stream' },
              credentials: 'omit', redirect: 'error', signal: controller.signal });
            if (!response.ok || !response.body) {
              if (response.status === 403) this.refuse(grant);
              throw Object.assign(new Error(`Telephony stream HTTP ${response.status}`), { status: response.status });
            }
            backoff = 500;
            try{opts?.onOpen?.()}catch{/* diagnostics observers cannot break streaming */}
            const reader = response.body.getReader(), decoder = new TextDecoder();
            let buffered = '';
            try {
              while (!controller.signal.aborted) {
                const { done, value } = await reader.read();
                if (done) {if(!controller.signal.aborted)opts?.onError?.(Object.assign(new Error("Telephony stream closed"),{category:"stream_closed",code:"stream_ended"}));break;}
                buffered += decoder.decode(value, { stream: true });
                buffered = buffered.replace(/\r\n/g, '\n');
                if (buffered.length > 65536) throw new Error('Telephony notification frame too large');
                let end: number;
                while ((end = buffered.indexOf('\n\n')) >= 0) {
                  const event = buffered.slice(0, end);
                  buffered = buffered.slice(end + 2);
                  const data = event.split('\n').filter(s => s.startsWith('data:')).map(s => s.slice(5).trimStart()).join('\n');
                  if (data) { try { onEvent(JSON.parse(data)); } catch { /* Observer/invalid event isolation. */ } }
                }
              }
            } finally { await reader.cancel().catch(() => {}); }
          } catch (e) {
            if (controller.signal.aborted) return;
            opts?.onError?.(e);
            backoff = Math.min(10000, backoff * 2);
          }
          if (!controller.signal.aborted) await retryPause(controller.signal, backoff);
        }
      } catch (e) { if (!controller.signal.aborted) opts?.onError?.(e); }
    })();
    return { close };
  }
}
