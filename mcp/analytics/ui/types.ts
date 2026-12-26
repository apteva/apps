// Shapes the panel reads from the Analytics API.
export interface Dimensions {
  apps: string[];
  topics: string[];
}

export interface DashboardWidget {
  id: number;
  dashboard_id?: number;
  type: "stat" | "timeseries" | "top" | "breakdown" | "feed" | "table";
  title: string;
  position: number;
  config: Record<string, unknown>;
}

export interface DashboardFilter {
  key: string;
  label: string;
  type: "select" | "multi_select" | "date_window";
  default?: string;
  options?: Array<{ value: string; label?: string } | string>;
  source?: Record<string, unknown>;
}

export interface Dashboard {
  id: number;
  project_id: string;
  name: string;
  description: string;
  config?: {
    filters?: DashboardFilter[];
  };
  widgets?: DashboardWidget[];
}

export interface EventPropertySpec {
  key: string;
  type: string;
  required?: boolean;
  description?: string;
  enum_values?: string[];
  pii_classification?: string;
  example_value?: string;
}

export interface EventIngestPolicy {
  target_topic?: string;
  bucket?: "none" | "hour" | "day" | "week" | "month";
  timezone?: string;
  timestamp_property?: string;
  operation?: "replace" | "increment" | "sum" | "min" | "max";
  value?: unknown;
  value_key?: string;
  output_property?: string;
  dimensions?: string[];
}

export interface EventSpec {
  id?: number;
  project_id: string;
  app: string;
  topic: string;
  kind: "occurrence" | "aggregate_observation";
  display_name: string;
  description: string;
  category: string;
  status: "draft" | "active" | "deprecated" | "blocked";
  validation_mode: "observe" | "warn" | "reject";
  ingest_mode?: "raw" | "upsert" | "raw_plus_rollup";
  upsert_policy?: EventIngestPolicy;
  rollup_policy?: EventIngestPolicy;
  properties: EventPropertySpec[];
}

export interface EventViolation {
  id: number;
  app: string;
  topic: string;
  violation_type: string;
  message: string;
  property_key?: string;
  seen_at: number;
}

export interface ObjectiveMetricQuery {
  aggregation:
    | "count"
    | "distinct"
    | "sum"
    | "sum_money"
    | "average"
    | "min"
    | "max"
    | "latest"
    | "change"
    | "metric";
  metric?: string;
  app?: string;
  topic?: string;
  source?: "track" | "auto" | "web" | "bus" | "rollup";
  value?: string;
  by?: string;
  where?: Record<string, unknown>;
  currency_field?: string;
  reporting_currency?: string;
  amount_unit?: "minor" | "major";
  rate_date_field?: string;
}

export interface TargetProgress {
  name: string;
  unit: string;
  currency?: string;
  direction: "at_least" | "at_most";
  period_start: number;
  period_end: number;
  target_id: number;
  actual_value?: number;
  target_value: number;
  progress_percent?: number;
  achieved: boolean;
  period_state: "upcoming" | "active" | "ended";
  status: "ok" | "error" | "no_data";
  error?: string;
  measured_at?: number;
  freshness?: string;
  data_verified?: boolean;
  health?: string;
  expected_value?: number;
  projected_value?: number;
  repeat?: string;
  timezone?: string;
  per_month?: number;
  months_left?: number;
  updated_at?: number;
  details?: {
    projects?: Array<{ project_id: string; name?: string; value?: number }>;
    months?: Array<{ start: number; end: number; value: number }>;
    quiet?: Array<{ project_id: string; name?: string; app?: string; topic: string; last_at: number }>;
  };
}

export interface ProjectInfo { id: string; name: string }

export interface TargetPeriod {
  period_start: number;
  period_end: number;
  target_value: number;
  direction: "at_least" | "at_most";
  actual_value?: number;
  achieved: boolean;
  status: "ok" | "error" | "no_data";
  error?: string;
}

export interface ObjectiveTarget {
  id: number;
  name: string;
  metric_key: string;
  target_value: number;
  unit: "money" | "count" | "percent" | "number";
  currency?: string;
  direction: "at_least" | "at_most";
  period_start: number;
  period_end: number;
  timezone: string;
  query: ObjectiveMetricQuery;
  repeat?: "" | "week" | "month" | "quarter" | "year";
  repeat_from?: number;
  history?: TargetPeriod[];
  last_progress?: TargetProgress;
}

export interface DashboardGoalProgress extends TargetProgress {
  objective_name: string;
  objective_status: string;
}

export interface ObjectiveTargetChoice extends ObjectiveTarget {
  objective_name: string;
  objective_status: string;
}

export interface Objective {
  id: number;
  name: string;
  description: string;
  scope?: string;
  project_ids?: string[];
  owner_type?: string;
  owner_id?: string;
  status: "draft" | "active" | "paused" | "archived";
  targets: ObjectiveTarget[];
  updated_at: number;
}

