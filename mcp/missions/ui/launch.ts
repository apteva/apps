export interface MissionScope {
  appName: string;
  installId: number;
  projectId: string;
}

function endpoint(scope: MissionScope, id: number, action: string) {
  const query = new URLSearchParams({ install_id: String(scope.installId), project_id: scope.projectId });
  return `/api/apps/${encodeURIComponent(scope.appName || "missions")}/missions/${id}/${action}?${query}`;
}

async function post(path: string, body: object) {
  const response = await fetch(path, {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!response.ok) {
    const message = (await response.json().catch(() => ({}))).error;
    throw Error(message || (response.status === 409 ? "Draft changed. Review the latest mission." : `Request failed (${response.status})`));
  }
  return response.json();
}

interface Installation {
  name: string;
  project_id?: string;
  installation_key: string;
  status: string;
  install_id: number;
}

// Use the current operator's normal agent creation path. The model supplies
// neither the Manager's capabilities nor its platform instructions.
async function createManager(scope: MissionScope, revision: string) {
  const response = await fetch("/api/apps?" + new URLSearchParams({ project_id: scope.projectId }), { credentials: "same-origin" });
  if (!response.ok) throw Error("Could not check the project's installed apps.");
  const apps: Installation[] = await response.json();
  const active = apps.filter(a => a.status === "running" && (!a.project_id || a.project_id === scope.projectId));
  if (!active.some(a => a.name === "missions" && a.install_id === scope.installId && a.project_id === scope.projectId))
    throw Error("Missions is unavailable in this project.");
  const a2a = active.find(a => a.name === "a2a" && a.installation_key === "default");
  const manager = await post("/api/agents", {
    project_id: scope.projectId,
    idempotency_key: `missions:${scope.installId}:${revision}:manager`,
    name: "Manager",
    icon: "manager",
    mode: "cautious",
    unconscious: false,
    start: true,
    labels: { mission_proposal: revision },
    bound_app_install_ids: a2a ? [scope.installId, a2a.install_id] : [scope.installId],
    capabilities: [{
      name: "apteva-server",
      allowed_tools: ["agents_list", "agents_get", "agents_create", "agents_start", "apps_list", "agents_send_event"],
    }],
    directive: "Wait for a mission brief. Read mission_get before acting. Follow the running-a-mission skill. Work only in this project. Create only the approved specialists, label them as instructed and attach Missions, A2A if available, and only the apps needed for their roles. Delegate via agent_ask or agents_send_event. Verify evidence against the checks and respect the designated reviewer. Obey spending, time and team limits. Ask before changing or sharing files, spending money, deleting data or taking external actions. Report blockers with mission_report.",
  });
  if (manager.status === "stopped") throw Error(manager.warning || "Start the existing Manager in Agents, then retry this draft.");
  if (!Number.isSafeInteger(manager.id) || manager.id <= 0 || manager.project_id !== scope.projectId)
    throw Error("Could not confirm Manager in this project. Review Agents before retrying.");
  return manager.id;
}

export async function reviewDraft(scope: MissionScope, id: number, revision: string, action: "launch" | "discard", needsManager: boolean) {
  const url = endpoint(scope, id, action);
  if (action === "discard" || !needsManager) return post(url, { revision, action });
  const prepared = await post(endpoint(scope, id, "prepare"), { revision, action: "prepare" });
  if (prepared.revision !== revision) throw Error("Review the latest draft before creating Manager.");
  const manager_id = await createManager(scope, revision);
  try {
    return await post(url, { revision, action, manager_id });
  } catch (error) {
    throw Error("Manager was created. Check Missions before retrying. " + (error instanceof Error ? error.message : ""));
  }
}
