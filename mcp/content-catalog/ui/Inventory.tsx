import { useEffect, useState, type FormEvent } from "react";
import { audienceLabel } from "./publication";

export const inventoryTabs = [
  "publications",
  "destinations",
  "distribution",
  "needs attention",
  "sync history",
  "integrations",
] as const;
export type InventoryTab = (typeof inventoryTabs)[number];
type Row = Record<string, any>;
type Action = (name: string, args: Row) => Promise<Row>;
type Props = {
  tab: InventoryTab;
  brands: { name: string; id: string }[];
  action: Action;
  open: (id: string) => void;
  refresh: () => Promise<void>;
};
const field =
  "rounded-md border border-border bg-bg-input px-3 py-2 text-sm min-w-0 max-w-full";
const btn =
  "rounded-md border border-border px-3 py-2 text-sm hover:bg-bg-hover disabled:opacity-50";
const primary = btn + " text-accent font-medium";
const card = "rounded-xl border border-border p-4 space-y-3";
const muted = "text-xs text-text-muted";
const row = "flex flex-wrap gap-2 items-center";
function date(x?: string) {
  if (!x) return "Unknown";
  const d = new Date(x);
  return isNaN(+d) ? x : d.toLocaleString();
}
function money(o: Row) {
  try {
    const fmt = new Intl.NumberFormat(undefined, {
      style: "currency",
      currency: o.currency,
    });
    return fmt.format(
      o.price_minor / 10 ** (fmt.resolvedOptions().maximumFractionDigits ?? 2),
    );
  } catch {
    return o.currency + " " + o.price_minor + " minor units";
  }
}
export function OfferList({ offers = [] }: { offers?: Row[] }) {
  return (
    <>
      {offers.map((o, i) => (
        <div key={i}>
          {money(o)} · {o.offer_type.replaceAll("_", " ")}{" "}
          {o.status !== "active" && o.status}
        </div>
      ))}
    </>
  );
}
function label(v: string) {
  return v?.replaceAll("_", " ") || "Unknown";
}
function select(
  name: string,
  options: Row[],
  value: string,
  change: (v: string) => void,
) {
  return (
    <select
      aria-label={name}
      className={field}
      value={value}
      onChange={(e) => change(e.target.value)}
    >
      <option value="">{name}</option>
      {options.map((x) => (
        <option key={x.id} value={x.id}>
          {x.name}
        </option>
      ))}
    </select>
  );
}
const choices = (words: string) =>
  words.split(" ").map((id) => ({ id, name: label(id) }));
function formData(e: FormEvent<HTMLFormElement>) {
  e.preventDefault();
  return Object.fromEntries(new FormData(e.currentTarget)) as Record<
    string,
    string
  >;
}
const colors: Record<string, string> = {
  published: "text-emerald-500",
  reported: "text-teal-500",
  scheduled: "text-blue-500",
  pending: "text-amber-500",
  preview: "text-violet-500",
  failed: "text-red-500",
  unpublished: "text-text",
  unknown: "text-text-muted",
};
function MatrixCell({ cell, open }: { cell: Row; open: Props["open"] }) {
  const ids: string[] = cell.post_ids;
  const title = (
    <span className={colors[cell.state]}>
      {cell.state === "reported"
        ? "Reported"
        : cell.state === "preview"
          ? "Derivative / preview"
          : label(cell.state)}
    </span>
  );
  if (!ids.length) return title;
  if (ids.length === 1)
    return (
      <button className="underline" onClick={() => open(ids[0])}>
        {title}
      </button>
    );
  return (
    <details>
      <summary className="cursor-pointer">
        {title} ({ids.length})
      </summary>
      {ids.map((id, i) => (
        <button
          className="block text-accent underline"
          key={id}
          onClick={() => open(id)}
        >
          Open post {i + 1}
        </button>
      ))}
    </details>
  );
}
export function Inventory({ tab, brands, action, open, refresh }: Props) {
  const [ds, setDs] = useState<Row[]>([]),
    [data, setData] = useState<Row>({}),
    [filter, setFilter] = useState<Row>({});
  const [pages, setPages] = useState<string[]>([]),
    [reload, reloadNow] = useState(0),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [notice, setNotice] = useState("");
  const [loading, setLoading] = useState(true),
    [editing, edit] = useState<Row | null>(null);
  const [query, search] = useState(""),
    [focus, setFocus] = useState("");
  const cursor = pages.at(-1) || "";
  const update = (key: string, value: any) => {
    setFilter((f) => ({ ...f, [key]: value }));
    setPages([]);
  };
  const destination = (id: string) => ds.find((d) => d.id === id);
  const brand = (id: string) =>
    brands.find((b) => b.id === id)?.name || "Unmapped";
  const call: Action = (name, input) =>
    action("content_catalog_" + name, input);
  useEffect(() => {
    let live = true;
    setLoading(true);
    setError("");
    async function load() {
      const dest = await call("destinations_list", {});
      if (!live) return;
      setDs(dest.destinations);
      const args = { ...filter, limit: 40, cursor };
      let result: Row = {};
      if (tab === "publications")
        result = await call("posts_list", { ...args, lifecycle: "all" });
      if (tab === "distribution")
        result = await call("distribution_matrix", {
          ...args,
          destination_ids: dest.destinations
            .slice(filter.start || 0, (filter.start || 0) + 20)
            .map((d: Row) => d.id),
        });
      if (tab === "needs attention")
        result = await call("reconciliation_list", args);
      if (tab === "sync history") result = await call("sync_list", args);
      if (tab === "integrations")
        result = await call("integrations_discover", {});
      if (tab === "destinations" && focus)
        result = await call("posts_list", {
          destination_id: focus,
          cursor,
          limit: 15,
          lifecycle: "all",
        });
      if (live) setData(result);
    }
    load()
      .catch((e) => {
        if (live) setError(e.message);
      })
      .finally(() => {
        if (live) setLoading(false);
      });
    return () => {
      live = false;
    };
  }, [action, tab, filter, cursor, reload, focus]);
  useEffect(() => {
    if (tab !== "sync history" && !ds.some((d) => d.running)) return;
    const id = setInterval(() => reloadNow((v) => v + 1), 10000);
    return () => clearInterval(id);
  }, [tab, ds]);
  async function perform(name: string, args: Row, msg: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await call(name, args);
      setNotice(msg);
      edit(null);
      reloadNow((v) => v + 1);
      await refresh();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  const filterControl = (name: string, k: string, options: Row[]) =>
    select(name, options, filter[k] || "", (v) => update(k, v));
  const postRows = (posts: Row[]) => (
    <div className="overflow-x-auto rounded-lg border border-border">
      <table className="w-full text-sm text-left">
        <thead className="bg-bg-input">
          <tr>
            {[
              "Publication",
              "Destination",
              "Access & offers",
              "Published",
              "Assets",
              "Status",
            ].map((h) => (
              <th key={h} className="p-3 whitespace-nowrap">
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {posts.map((p) => (
            <tr key={p.id} className="border-t border-border align-top">
              <td className="p-3">
                <button
                  className="block text-left text-accent font-medium max-w-xs truncate"
                  onClick={() => open(p.id)}
                >
                  {p.title ||
                    p.details.body ||
                    p.external_post_id ||
                    "Untitled post"}
                </button>
                <div className={muted}>
                  {brand(p.brand_id)} ·{" "}
                  {p.details.content_type || "Unspecified"}
                </div>
              </td>
              <td className="p-3">
                {destination(p.destination_id)?.name || p.destination}
                <div className={muted}>
                  {p.destination} {p.details.subdestination_id}
                </div>
              </td>
              <td className="p-3">
                {audienceLabel(p)}
                <OfferList offers={p.details.offers} />
              </td>
              <td className="p-3">
                {date(p.actual_at)}
                {p.external_url && (
                  <a
                    href={p.external_url}
                    className="block text-accent underline"
                    target="_blank"
                    rel="noreferrer"
                  >
                    Original ↗
                  </a>
                )}
              </td>
              <td className="p-3">
                <button
                  className="text-accent underline"
                  onClick={() => edit(p)}
                >
                  {p.asset_ids.length} · Review
                </button>
              </td>
              <td className="p-3">
                <span className={colors[p.details.stage] || ""}>
                  {label(p.details.stage || p.status)}
                </span>
                <div className={muted}>
                  {p.status === "provider_reported_published"
                    ? "Provider reported"
                    : p.status === "verified_published"
                      ? "Verified"
                      : p.details.source || "Manual"}
                </div>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {!posts.length && (
        <p className="p-5 text-sm text-text-muted">
          No publications match this view.
        </p>
      )}
    </div>
  );
  const controls = (d: Row) => (
    <div className={row}>
      {d.running ? (
        <span className="text-amber-500">Sync in progress</span>
      ) : (
        <>
          <button
            className={primary}
            disabled={busy}
            onClick={() =>
              perform(
                "integrations_sync",
                { destination_id: d.id, mode: "full" },
                "Full sync queued. Follow progress in Sync history.",
              )
            }
          >
            Sync now
          </button>
          <details>
            <summary className="cursor-pointer text-accent">
              Import history
            </summary>
            <form
              className={row + " mt-2"}
              onSubmit={(e) => {
                const values = formData(e);
                perform(
                  "integrations_sync",
                  {
                    destination_id: d.id,
                    mode: values.mode,
                    drafts: !!values.drafts,
                    ...(values.from
                      ? { from: new Date(values.from).toISOString() }
                      : {}),
                    ...(values.to
                      ? { to: new Date(values.to).toISOString() }
                      : {}),
                  },
                  "Scan queued. See Sync history for the results.",
                );
              }}
            >
              <label>
                From <input type="date" name="from" className={field} />
              </label>
              <label>
                Before <input type="date" name="to" className={field} />
              </label>
              <label>
                <input type="checkbox" name="drafts" /> Include drafts
              </label>
              <select className={field} name="mode">
                <option value="preview">Preview only</option>
                <option value="historical">Import</option>
              </select>
              <button className={btn}>Start</button>
            </form>
          </details>
        </>
      )}
      <button
        disabled={busy}
        className={btn}
        onClick={() =>
          perform(
            "destinations_update",
            {
              destination_id: d.id,
              enabled: !d.enabled,
              expected_revision: d.revision,
            },
            d.enabled
              ? "Automatic sync paused. Existing records retained."
              : "Automatic sync enabled.",
          )
        }
      >
        {d.enabled ? "Pause sync" : "Enable automatic sync"}
      </button>
    </div>
  );
  const empty = (text: string) => (
    <p className="rounded-lg border border-dashed border-border p-6 text-sm text-text-muted">
      {text}
    </p>
  );
  return (
    <section className="space-y-4 text-sm">
      <div className={row}>
        <h2 className="text-lg capitalize font-semibold mr-auto">{tab}</h2>
        <button className={btn} onClick={() => reloadNow((v) => v + 1)}>
          Reload
        </button>
      </div>
      {error && (
        <p role="alert" className="text-red-400 break-words">
          {error}
        </p>
      )}
      {notice && (
        <p role="status" className="text-emerald-500">
          {notice}
        </p>
      )}
      {editing && (
        <AssetReview
          key={editing.id}
          post={editing}
          call={call}
          close={() => edit(null)}
          busy={busy}
          save={(ids) =>
            perform(
              "posts_link_assets",
              {
                post_id: editing.id,
                asset_ids: ids,
                expected_revision: editing.revision,
              },
              "Asset links updated.",
            )
          }
        />
      )}
      {["publications", "distribution"].includes(tab) && (
        <div className={row}>
          <form
            className={row}
            onSubmit={(e) => {
              e.preventDefault();
              update("query", query);
            }}
          >
            <input
              className={field}
              placeholder={
                tab === "distribution"
                  ? "Search assets"
                  : "Title, caption, URL or native ID"
              }
              value={query}
              onChange={(e) => search(e.target.value)}
            />
            <button className={btn}>Search</button>
          </form>
          {filterControl("All brands", "brand_id", brands)}
          {tab === "distribution" && (
            <>
              {ds.length > 20 && (
                <select
                  aria-label="Destination columns"
                  className={field}
                  onChange={(e) => update("start", Number(e.target.value))}
                >
                  {Array.from({ length: Math.ceil(ds.length / 20) }, (_, i) => (
                    <option key={i} value={i * 20}>
                      Destinations {i * 20 + 1}–
                      {Math.min(ds.length, (i + 1) * 20)}
                    </option>
                  ))}
                </select>
              )}
              {select("Published on", ds, filter.published_on?.[0] || "", (v) =>
                update("published_on", v ? [v] : []),
              )}
              {select(
                "Confirmed absent on",
                ds,
                filter.unpublished_on?.[0] || "",
                (v) => update("unpublished_on", v ? [v] : []),
              )}
            </>
          )}
        </div>
      )}
      {["publications", "needs attention", "sync history"].includes(tab) && (
        <div className={row}>
          {filterControl("All destinations", "destination_id", ds)}
          {tab === "publications" && (
            <>
              {filterControl(
                "Any status",
                "stage",
                choices(
                  "draft planned scheduled publishing submitted published failed rejected removed unknown",
                ),
              )}
              {filterControl(
                "Any access",
                "audience_type",
                choices("public restricted private unknown"),
              )}
              {filterControl(
                "Any verification",
                "verification",
                choices("verified reported unknown"),
              )}
              {filterControl(
                "Any media",
                "association",
                choices("linked unresolved"),
              )}
              {filterControl(
                "Any source",
                "source",
                choices("social external manual"),
              )}
              {filterControl(
                "Individual purchase",
                "purchase",
                choices("available"),
              )}
              <label>
                From{" "}
                <input
                  type="date"
                  className={field}
                  onChange={(e) => update("from", e.target.value)}
                />
              </label>
              <label>
                Before{" "}
                <input
                  type="date"
                  className={field}
                  onChange={(e) => update("to", e.target.value)}
                />
              </label>
            </>
          )}
        </div>
      )}
      {tab === "publications" && (
        <details className={card}>
          <summary className="cursor-pointer font-medium">
            Record a publication
          </summary>
          <form
            className={row}
            onSubmit={(e) => {
              const v = formData(e);
              perform(
                "posts_record",
                {
                  ...v,
                  evidence_source: "manual",
                  actual_at: v.actual_at
                    ? new Date(v.actual_at).toISOString()
                    : "",
                  asset_ids: [],
                },
                "Publication recorded.",
              );
            }}
          >
            <select name="destination_id" required className={field}>
              <option value="">Destination</option>
              {ds.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.name}
                </option>
              ))}
            </select>
            <select name="brand_id" required className={field}>
              <option value="">Mapped brand</option>
              {brands.map((b) => (
                <option key={b.id} value={b.id}>
                  {b.name}
                </option>
              ))}
            </select>
            <input name="title" className={field} placeholder="Title" />
            <textarea name="body" className={field} placeholder="Post text" />
            <select name="content_type" className={field}>
              <option value="text">Text only</option>
              <option value="media">Media to link</option>
            </select>
            <select name="status" className={field}>
              {choices(
                "planned scheduled submitted provider_reported_published verified_published failed removed unknown",
              ).map((x) => (
                <option key={x.id} value={x.id}>
                  {x.name}
                </option>
              ))}
            </select>
            <input
              name="external_post_id"
              className={field}
              placeholder="Native ID"
            />
            <input
              name="external_url"
              type="url"
              className={field}
              placeholder="Publication URL"
            />
            <label>
              Published{" "}
              <input className={field} type="datetime-local" name="actual_at" />
            </label>
            <button className={primary} disabled={busy}>
              Save record
            </button>
          </form>
        </details>
      )}
      {loading && <p className={muted}>Loading inventory…</p>}
      {tab === "publications" && data.posts && postRows(data.posts)}
      {tab === "destinations" && (
        <>
          <details className={card} open={!ds.length || undefined}>
            <summary className="cursor-pointer font-medium">
              Add external destination
            </summary>
            <form
              className={row}
              onSubmit={(e) =>
                perform(
                  "destinations_create",
                  formData(e),
                  "Destination created.",
                )
              }
            >
              <input
                required
                name="name"
                className={field}
                placeholder="Display name"
              />
              <input
                required
                name="platform"
                className={field}
                placeholder="Platform"
              />
              <input
                required
                name="account_ref"
                className={field}
                placeholder="Stable account ID"
              />
              <select required name="brand_id" className={field}>
                <option value="">Brand</option>
                {brands.map((b) => (
                  <option key={b.id} value={b.id}>
                    {b.name}
                  </option>
                ))}
              </select>
              <button disabled={busy} className={primary}>
                Add
              </button>
            </form>
          </details>
          <p className={muted}>
            Map Social accounts in Integrations. External destinations accept
            imports through the Catalog sync tools.
          </p>
          {ds.map((d) => (
            <article className={card} key={d.id}>
              <div className={row}>
                <button
                  className="font-semibold text-accent mr-auto"
                  onClick={() => {
                    setPages([]);
                    setData({});
                    setFocus(focus === d.id ? "" : d.id);
                  }}
                >
                  {d.name} · {d.publications} publications
                </button>
                <span>
                  {d.platform} · {d.brands.map(brand).join(", ")}
                </span>
              </div>
              <div className={muted}>
                {d.account_ref} · {d.connection} · Last successful sync{" "}
                {date(d.last_success)} · Last full scan {date(d.last_full)}
              </div>
              {d.source === "social" && d.brand_id && controls(d)}
              {focus === d.id && (
                <>
                  <p>
                    Destination ID <code>{d.id}</code>
                  </p>
                  <p>
                    Provider history{" "}
                    {d.coverage.complete
                      ? "complete within scope"
                      : "partial or unknown"}{" "}
                    · {d.coverage.scope || "Unknown scope"} · Observed{" "}
                    {date(d.coverage.observed_at)}
                  </p>
                  {data.posts && postRows(data.posts)}
                </>
              )}
            </article>
          ))}
        </>
      )}
      {tab === "integrations" && (
        <>
          <p>
            Social imports stored history for mapped accounts. Publishing,
            credentials and provider backfills stay in Social.
          </p>
          {data.installations?.length === 0 &&
            empty(
              "Bind a Social installation in the app settings, then reload to map its accounts. Catalog also works without Social.",
            )}
          {data.installations?.map((inst: Row) => (
            <div key={inst.install_id} className="space-y-3">
              <h3 className="font-semibold">
                Social · installation {inst.install_id}
              </h3>
              {inst.error && <p role="alert">{inst.error}</p>}
              {inst.accounts?.map((acct: Row) => {
                const d = ds.find(
                  (x) =>
                    x.account_ref ===
                      "social:" + inst.install_id + ":account:" + acct.id &&
                    x.platform === acct.platform,
                );
                const profileBrands = new Set(
                  ds
                    .filter(
                      (d) =>
                        d.source === "social" &&
                        d.install_id === inst.install_id &&
                        d.profile_id === acct.profile_id &&
                        d.brand_id &&
                        acct.profile_id,
                    )
                    .map((d) => d.brand_id),
                );
                const suggested =
                  profileBrands.size === 1 ? [...profileBrands][0] : "";
                return (
                  <article className={card} key={acct.id}>
                    <div className={row}>
                      <strong>
                        {acct.display_name || acct.external_account_id}
                      </strong>
                      <span>
                        {acct.platform} · {acct.status} ·{" "}
                        {inst.profiles?.find(
                          (p: Row) => p.id === acct.profile_id,
                        )?.name || "No profile"}
                      </span>
                      <span className="ml-auto">
                        {d?.brand_id ? brand(d.brand_id) : "Unmapped"}
                      </span>
                    </div>
                    {acct.status === "active" && (
                      <form
                        key={d?.revision || 0}
                        className={row}
                        onSubmit={(e) => {
                          const v = formData(e);
                          perform(
                            "integrations_map",
                            {
                              install_id: inst.install_id,
                              account_id: acct.id,
                              expected_revision: d?.revision,
                              brand_id: v.brand_id,
                              enabled: !!v.enabled,
                              storage_install_id: v.shared
                                ? data.storage_install_id
                                : 0,
                              interval_minutes: +v.interval,
                              full_minutes: +v.full,
                            },
                            "Account mapping saved.",
                          );
                        }}
                      >
                        <select
                          required
                          name="brand_id"
                          defaultValue={d?.brand_id || suggested || ""}
                          className={field}
                        >
                          <option value="">Choose brand</option>
                          {brands.map((b) => (
                            <option key={b.id} value={b.id}>
                              {b.name}
                            </option>
                          ))}
                        </select>
                        <label>
                          Recent (min){" "}
                          <input
                            name="interval"
                            className={field + " w-24"}
                            type="number"
                            min={1}
                            required
                            defaultValue={d?.interval_minutes || 15}
                          />
                        </label>
                        <label>
                          Full (min){" "}
                          <input
                            name="full"
                            className={field + " w-24"}
                            type="number"
                            min={1}
                            required
                            defaultValue={d?.full_minutes || 1440}
                          />
                        </label>
                        <label>
                          <input
                            type="checkbox"
                            name="enabled"
                            defaultChecked={d ? !!d.enabled : true}
                          />{" "}
                          Automatic sync
                        </label>
                        {!!data.storage_install_id && (
                          <label>
                            <input
                              type="checkbox"
                              name="shared"
                              defaultChecked={
                                d?.storage_install_id ===
                                data.storage_install_id
                              }
                            />{" "}
                            Confirm same Storage #{data.storage_install_id} and
                            media project
                          </label>
                        )}
                        <button disabled={busy} className={primary}>
                          Save mapping
                        </button>
                      </form>
                    )}
                    {d?.brand_id && controls(d)}
                  </article>
                );
              })}
            </div>
          ))}
        </>
      )}
      {tab === "distribution" && data.assets && (
        <>
          <p className={muted}>
            Reported means provider evidence only. Unknown includes incomplete
            history and unresolved media. Click a status to inspect its
            evidence.
          </p>
          <div className="overflow-x-auto rounded-lg border border-border">
            <table className="text-left w-full">
              <thead>
                <tr>
                  <th className="p-3">Asset</th>
                  {data.destinations.map((d: Row) => (
                    <th key={d.id} className="p-3">
                      {d.name}
                      <div className={muted}>
                        {d.complete ? "Complete" : "Limited coverage"}
                      </div>
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {data.assets.map((a: Row) => (
                  <tr className="border-t border-border" key={a.id}>
                    <td className="p-3">
                      {a.name}
                      <div className={muted}>{brand(a.brand_id)}</div>
                    </td>
                    {data.destinations.map((d: Row) => (
                      <td key={d.id} className="p-3 whitespace-nowrap">
                        <MatrixCell cell={a.cells[d.id]} open={open} />
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {!data.assets.length && empty("No assets match these conditions.")}
        </>
      )}
      {tab === "needs attention" &&
        data.issues?.map((i: Row) => (
          <article key={i.seq} className={card}>
            <strong>
              {i.name} · {i.kind}
            </strong>
            <p>
              {i.title} {i.message}
            </p>
            <div className={row}>
              {i.post_id && (
                <>
                  <button className={btn} onClick={() => open(i.post_id)}>
                    Review post
                  </button>
                  <button
                    className={btn}
                    onClick={() =>
                      call("posts_get", { id: i.post_id })
                        .then((r) => edit(r.post))
                        .catch((e) => setError(e.message))
                    }
                  >
                    Review assets
                  </button>
                </>
              )}
              {["resolve", "dismiss"].map((op) => (
                <button
                  key={op}
                  disabled={busy}
                  className={btn + " capitalize"}
                  onClick={() =>
                    perform(
                      "reconciliation_" + op,
                      {
                        post_id: i.post_id,
                        kind: i.kind,
                        destination_id: i.destination_id,
                        expected_revision: i.revision,
                      },
                      "Issue updated.",
                    )
                  }
                >
                  {op}
                </button>
              ))}
            </div>
          </article>
        ))}
      {data.issues?.length === 0 && empty("No open issues in this view.")}
      {tab === "sync history" &&
        data.runs?.map((r: Row) => (
          <article className={card} key={r.id}>
            <div className={row}>
              <strong>
                {destination(r.destination_id)?.name || r.destination_id} ·{" "}
                {r.mode}
              </strong>
              <span>{r.status}</span>
              <span className={muted}>{date(r.started_at)}</span>
              {r.status === "running" && (
                <button
                  disabled={busy}
                  className={btn}
                  onClick={() =>
                    perform(
                      "sync_cancel",
                      { sync_run_id: r.id },
                      "Run cancelled.",
                    )
                  }
                >
                  Cancel
                </button>
              )}
            </div>
            <p>
              {r.observed} observed {r.expected ? "of " + r.expected : ""} ·{" "}
              {r.created} new · {r.updated} updated · {r.unchanged} unchanged ·{" "}
              {r.unmatched} unmatched · {r.errors} errors
            </p>
            {r.message && <p className="text-amber-500">{r.message}</p>}
            <details>
              <summary className="cursor-pointer">
                Coverage and checkpoint
              </summary>
              <pre className="whitespace-pre-wrap break-words text-xs">
                {JSON.stringify(JSON.parse(r.coverage), null, 2)}
              </pre>
              <p>{r.checkpoint}</p>
            </details>
          </article>
        ))}
      {data.runs?.length === 0 && empty("No sync runs recorded.")}
      {(cursor || data.next_cursor) && (
        <div className={row}>
          <button
            disabled={!cursor || loading}
            className={btn}
            onClick={() => setPages((p) => p.slice(0, -1))}
          >
            Previous
          </button>
          Page {pages.length + 1}
          <button
            disabled={!data.next_cursor || loading}
            className={btn}
            onClick={() => setPages((p) => [...p, data.next_cursor])}
          >
            Next
          </button>
        </div>
      )}
    </section>
  );
}

function AssetReview({
  post,
  call,
  close,
  busy,
  save,
}: {
  post: Row;
  call: Action;
  close: () => void;
  busy: boolean;
  save: (ids: string[]) => void;
}) {
  const [ids, set] = useState<string[]>(post.asset_ids),
    [hits, show] = useState<Row[]>([]),
    [error, fail] = useState("");
  return (
    <section className={card}>
      <div className={row}>
        <strong>
          Review media · {post.title || post.external_post_id || post.id}
        </strong>
        <button className={btn + " ml-auto"} onClick={close}>
          Close
        </button>
      </div>
      {post.details.links?.map((link: Row, i: number) => (
        <p key={i} className={muted}>
          {link.role} {i + 1} · {link.method || "Unknown source"} ·{" "}
          {link.status}{" "}
          {link.evidence?.storage_file_id &&
            " · Storage file " + link.evidence.storage_file_id}
        </p>
      ))}
      <p className={muted}>
        Choose all matching files in order. Saving confirms this selection and
        preserves it on future imports.
      </p>
      {ids.map((id) => (
        <div key={id} className={row}>
          {hits.find((h) => h.id === id)?.name || id}
          <button
            className="text-accent"
            onClick={() => set(ids.filter((x) => x !== id))}
          >
            Remove
          </button>
        </div>
      ))}
      <form
        className={row}
        onSubmit={async (e) => {
          const v = formData(e);
          try {
            const result = await call("search", {
              entity_type: "assets",
              brand_id: post.brand_id,
              query: v.q,
              limit: 25,
            });
            show(result.assets.items);
            fail(result.assets.items.length ? "" : "No matching assets");
          } catch (e) {
            fail((e as Error).message);
          }
        }}
      >
        <input
          name="q"
          placeholder="Search files in this brand"
          className={field}
        />
        <button className={btn}>Find assets</button>
      </form>
      {error && <p>{error}</p>}
      {hits.map((h) => (
        <div className={row} key={h.id}>
          <button
            className={btn}
            disabled={ids.includes(h.id)}
            onClick={() => set([...ids, h.id])}
          >
            Add
          </button>
          {h.title || h.name} · {h.session_title}
        </div>
      ))}
      <button className={primary} disabled={busy} onClick={() => save(ids)}>
        Confirm {ids.length} assets
      </button>
    </section>
  );
}
