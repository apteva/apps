import {useState} from "react";

interface Setup {
  ready: boolean;
  application_id?: string;
  recommended_profile_id?: string;
  profiles: {id:string; name:string; destinations?:string[]}[];
}

interface Props {
  route: string;
  configured: boolean;
  request: (body:Record<string,unknown>)=>Promise<Setup>;
  refresh: ()=>Promise<void>;
}

export default function ExternalForwarding({route, configured, request, refresh}:Props) {
  const [setup,setSetup] = useState<Setup>();
  const [profile,setProfile] = useState("");
  const [busy,setBusy] = useState(false);
  const [error,setError] = useState("");
  const check = async (apply:boolean) => {
    setBusy(true);
    setError("");
    try {
      const result = await request({route_id:route, apply, ...(apply ? {profile_id:profile} : {})});
      setSetup(result);
      setProfile(result.recommended_profile_id ?? "");
      if (result.ready && apply) await refresh();
    } catch (e) {
      setError((e as Error).message || "Unable to verify forwarding");
    } finally {
      setBusy(false);
    }
  };
  return <div className="mt-2 space-y-1 text-xs">
    {!setup && <button type="button" className="text-left text-accent hover:underline disabled:opacity-50"
      disabled={busy} onClick={()=>void check(false)}>
      {busy ? "Checking forwarding…" : configured ? "Check external forwarding" : "Configure external forwarding"}
    </button>}
    {setup?.ready && <p role="status" className="text-success">External forwarding ready</p>}
    {setup && !setup.ready && <>
      <p>Set up outbound calls only. Incoming SIP routing stays unchanged.</p>
      <label className="block">Outbound voice profile
        <select className="mt-1 h-8 w-full rounded border border-border bg-bg" value={profile}
          onChange={event=>setProfile(event.target.value)} disabled={busy}>
          <option value="">Choose profile</option>
          {setup.profiles.map(p=><option key={p.id} value={p.id}>{p.name} · {p.id}</option>)}
        </select>
      </label>
      <button type="button" className="rounded bg-accent px-2 py-1 text-bg disabled:opacity-50"
        disabled={busy || !profile} onClick={()=>void check(true)}>{busy ? "Setting up…" : "Enable forwarding"}</button>
    </>}
    {error && <p role="alert" className="break-words text-warn">{error}</p>}
    {setup && <button type="button" className="ml-1 hover:underline" disabled={busy}
      onClick={()=>{setSetup(undefined);setError("");}}>{setup.ready ? "Close" : "Cancel"}</button>}
  </div>;
}
