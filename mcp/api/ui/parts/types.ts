export interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
}

export interface APIRecord {
  id: number;
  slug: string;
  name: string;
  description?: string;
  status: string;
  hostname?: string;
  dns_mode: string;
  dns_status?: string;
  ingress_status?: string;
  allow_http?: boolean;
  cors_json?: string;
  auth_json?: string;
  openapi_json?: string;
  browser_origins_pending?: boolean;
  browser_origins_error?: string;
  exposure_error?: string;
  created_at?: string;
  updated_at?: string;
}

export interface APIRoute {
  id: number;
  api_id: number;
  method: string;
  path_pattern: string;
  target_kind: string;
  target_ref: string;
  target_path?: string;
  target_stage?: string;
  events_json?: string;
  websocket_json?: string;
  auth_json?: string;
  cors_json?: string;
  openapi_json?: string;
  timeout_ms: number;
  enabled: boolean;
  priority: number;
  updated_at?: string;
}

export interface KeyLimits {
  allowed_routes?: string[];
  allowed_methods?: string[];
  allowed_cidrs?: string[];
  allowed_stages?: string[];
  read_only?: boolean;
}

export interface APIKey {
  id: number;
  api_id: number;
  name: string;
  key_prefix: string;
  status: string;
  subject_type?: string;
  subject_id?: string;
  scopes?: string[];
  claims?: Record<string, unknown>;
  metadata?: Record<string, unknown>;
  expires_at?: string;
  last_used_at?: string;
  created_at?: string;
  revoked_at?: string;
  limits?: KeyLimits;
  template_id?: number;
}

export interface KeyTemplate {
  id: number;
  api_id: number;
  name: string;
  description?: string;
  scopes?: string[];
  claims?: Record<string, unknown>;
  limits?: KeyLimits;
  ttl_seconds?: number;
  usage_plan_id?: number;
  updated_at?: string;
}

export interface UsagePlan {
  id: number;
  api_id: number;
  name: string;
  rate_limit: number;
  interval_seconds: number;
  burst: number;
}

export interface APIStage {
  id: number;
  api_id: number;
  name: string;
  configuration_id: number;
  previous_configuration_id: number;
  hostname?: string;
  status: string;
  auth_json?: string;
  cors_json?: string;
  vars?: Record<string, string>;
  rev: number;
  updated_at?: string;
}

export interface APIConfiguration {
  id: number;
  api_id: number;
  version: number;
  name: string;
  description?: string;
  openapi_json?: string;
  created_at?: string;
}

export interface RequestLog {
  id: number;
  route_id?: number;
  hostname: string;
  method: string;
  path: string;
  status_code: number;
  target_kind?: string;
  target_ref?: string;
  target_stage?: string;
  auth_kind?: string;
  subject?: string;
  duration_ms: number;
  error?: string;
  request_id?: string;
  stage_id?: number;
  configuration_id?: number;
  bytes_in?: number;
  bytes_out?: number;
  close_code?: number;
  close_reason?: string;
  created_at?: string;
}

export type CallTool = (tool: string, args: Record<string, unknown>) => Promise<any>;

/** Everything a tab needs about the selected API. */
export interface GatewayData {
  api: APIRecord;
  routes: APIRoute[];
  keys: APIKey[];
  stages: APIStage[];
  configurations: APIConfiguration[];
  plans: UsagePlan[];
  templates: KeyTemplate[];
  logs: RequestLog[];
}

export interface TabProps {
  data: GatewayData;
  call: CallTool;
  /** Reload the selected API's data after a change. */
  reload(): Promise<void>;
  notify(message: string, tone?: "ok" | "error"): void;
  gatewayBase: string;
  projectId: string;
  installId: number;
}
