import { useState } from "react";
import { Workflow } from "lucide-react";
import { Frame, useData, type Host, type Scope } from "./widget";
type Counts = Record<string, number>;
type Activity = { active: number; start: string; hours: Counts[] };
const series = [
  ["completed", "Succeeded", "var(--ok)"],
  ["failed", "Failed", "var(--fail)"],
  ["cancelled", "Cancelled", "var(--muted)"],
  ["running", "Running", "var(--live)"],
];
const total = (c: Counts) => Object.values(c).reduce((a, b) => a + b, 0);

export default function WorkflowOverviewWidget(host: Host) {
  return (
    <Overview
      key={JSON.stringify([
        host.projectId,
        host.installId,
        host.dashboardScope,
      ])}
      {...host}
    />
  );
}
function Overview(host: Host) {
  const [selected, select] = useState("");
  return <Content key={selected} scope={{ host, selected }} select={select} />;
}
function Content({
  scope,
  select,
}: {
  scope: Scope;
  select: (v: string) => void;
}) {
  const result = useData<Activity>(scope, "overview", 30000);
  return (
    <Frame
      scope={scope}
      title="Workflows"
      icon={<Workflow size={17} />}
      resource={result}
      select={select}
    >
      {result.data && <Summary {...result.data} />}
    </Frame>
  );
}
function Summary({ active, start, hours }: Activity) {
  const sum: Counts = { completed: 0, failed: 0, running: 0, cancelled: 0 };
  for (const h of hours)
    for (const [k, v] of Object.entries(h)) sum[k] = (sum[k] || 0) + v;
  const finished = sum.completed + sum.failed;
  const peak = Math.max(0, ...hours.map(total));
  const time = (i: number) =>
    new Date(Date.parse(start) + i * 3600000).toLocaleTimeString([], {
      hour: "2-digit",
      minute: "2-digit",
    });
  const [hour, setHour] = useState<number>();
  return (
    <div className="wf-pad wf-activity">
      <style>{styles}</style>
      <div className="wf-line">
        <small>Last 24 hours</small>
        <small>
          {total(sum) === 0 ? "No runs yet" : "Peak " + peak + "/h"}
        </small>
      </div>
      <div className="wf-stats">
        <div>
          <small>Active workflows</small>
          <strong>{active}</strong>
        </div>
        <div>
          <small>Total runs</small>
          <strong>{total(sum).toLocaleString()}</strong>
        </div>
        <div title="Succeeded divided by finished runs, excluding cancellations">
          <small>Success rate</small>
          <strong>
            {finished
              ? ((100 * sum.completed) / finished).toFixed(1) + "%"
              : "—"}
          </strong>
        </div>
      </div>
      <small>
        {hour === undefined
          ? "Runs per hour"
          : time(hour) +
            " – " +
            time(hour + 1) +
            " · " +
            total(hours[hour]) +
            " runs · " +
            (hours[hour].failed || 0) +
            " failed"}
      </small>
      <div
        className="wf-bars"
        role="img"
        aria-label={
          "Runs by hour, oldest first. " + hours.map(total).join(", ")
        }
        onMouseLeave={() => setHour(undefined)}
      >
        {hours.map((h, i) => (
          <div
            key={i}
            onMouseEnter={() => setHour(i)}
            onClick={() => setHour(i === hour ? undefined : i)}
          >
            {series.map(([key, , color]) =>
              h[key] ? (
                <div
                  key={key}
                  style={{
                    height: (100 * h[key]) / peak + "%",
                    background: color,
                  }}
                />
              ) : null,
            )}
          </div>
        ))}
      </div>
      <div className="wf-line">
        <small>24h ago</small>
        <small>12h ago</small>
        <small>Now</small>
      </div>
      <div className="wf-line wf-legend">
        {series.map(([key, label, color]) =>
          key === "cancelled" && !sum[key] ? null : (
            <span key={key} className="wf-status">
              <i style={{ background: color }} />
              <small>{label}</small>
              <b>{sum[key]}</b>
            </span>
          ),
        )}
      </div>
    </div>
  );
}
const styles = `
.wf-activity{flex:1;display:flex;flex-direction:column;gap:8px}
.wf-activity .wf-stats{display:grid;grid-template-columns:repeat(3,1fr);gap:8px;margin:6px 0 12px}
.wf-activity .wf-stats>div{display:flex;flex-direction:column;justify-content:space-between}
.wf-activity strong{font-size:clamp(20px,7cqw,30px);letter-spacing:-.7px;font-weight:600}
.wf-activity .wf-bars{flex:1;min-height:110px;display:flex;gap:clamp(2px,1cqw,8px);background:repeating-linear-gradient(to top,var(--edge) 0px,var(--edge) 1px,transparent 1px,transparent 33.333%);border-top:1px solid var(--edge)}
.wf-activity .wf-bars>div{display:flex;flex:1;flex-direction:column-reverse}
.wf-activity .wf-bars>div:hover{background:var(--bg-hover)}
.wf-activity .wf-bars>div>div:last-child{border-radius:3px 3px 0 0}
.wf-activity .wf-legend{flex-wrap:wrap;border-top:1px solid var(--edge);margin-top:8px;padding-top:14px}
.wf-legend i{border-radius:50%;width:7px;height:7px}
.wf-home .wf-legend .wf-status{gap:4px}
`;
