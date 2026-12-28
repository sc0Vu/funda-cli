// funda web UI: listings with filters, a map, and a listing detail page.
// Plain ES module, no build step. All text from listings goes through
// textContent (see h), never innerHTML, because it comes from scraped sites.

const app = document.getElementById("app");
const summary = document.getElementById("summary");

const FILTERS = ["source", "category", "city", "postcode", "min_price", "max_price", "min_area", "min_bedrooms", "details", "removed", "limit", "offset", "view"];

let sourcesCache = null;
let citiesCache = null;
let activeMap = null;

// h builds a DOM element. attrs keys starting with "on" become listeners.
function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    else el.setAttribute(k, v === true ? "" : String(v));
  }
  for (const c of children.flat(Infinity)) {
    if (c === undefined || c === null || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}

async function api(path) {
  const res = await fetch("/api/v1/" + path, { headers: { Accept: "application/json" } });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(body.error || res.status + " " + res.statusText);
  return body;
}

// post sends a state-changing request. The X-Funda-Action header proves it
// comes from this page: other sites cannot add it (see api/actions.go).
async function post(path, body, method = "POST") {
  const res = await fetch("/api/v1/" + path, {
    method, headers: { Accept: "application/json", "Content-Type": "application/json", "X-Funda-Action": "1" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const out = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(out.error || res.status + " " + res.statusText);
  return out;
}

async function sourceInfo(key) {
  if (!sourcesCache) sourcesCache = await api("sources");
  return sourcesCache.find((s) => s.key === key) || {};
}

const euro = new Intl.NumberFormat("nl-NL", { style: "currency", currency: "EUR", maximumFractionDigits: 0 });
const fmtPrice = (n) => (n > 0 ? euro.format(n) : "–");
const fmtArea = (n) => (n > 0 ? Math.round(n) + " m²" : "–");
const fmtPostcode = (p) => (p && p.length === 6 ? p.slice(0, 4) + " " + p.slice(4) : p || "–");
const fmtDate = (s) => (s ? new Date(s).toLocaleString() : "–");
const title = (l) => l.address || l.id;

function statusBadge(status) {
  const s = (status || "").toLowerCase();
  if (!s) return null;
  let cls = "badge";
  if (/beschikbaar|available|active|te huur|te koop/.test(s)) cls += " good";
  else if (/onder|option|optie|reserved|bod/.test(s)) cls += " warn";
  else if (/verhuurd|verkocht|removed|rented|sold|gone/.test(s)) cls += " bad";
  return h("span", { class: cls }, status);
}

function clearMap() {
  if (activeMap) {
    activeMap.remove();
    activeMap = null;
  }
}

function drawMap(container, listings, zoom) {
  clearMap();
  const points = listings.filter((l) => l.latitude && l.longitude);
  if (!points.length || !window.L) {
    container.replaceWith(h("div", { class: "empty" }, "No coordinates to show. Listings get coordinates when their details are fetched, and some sources have none."));
    return;
  }
  activeMap = L.map(container);
  L.tileLayer("https://tile.openstreetmap.org/{z}/{x}/{y}.png", {
    maxZoom: 19,
    attribution: '&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> contributors',
  }).addTo(activeMap);
  const bounds = [];
  for (const l of points) {
    const ll = [l.latitude, l.longitude];
    bounds.push(ll);
    const popup = h("div", {},
      h("a", { href: detailHref(l) }, title(l)), h("br"),
      fmtPrice(l.price) + " · " + fmtArea(l.living_area) + " · " + l.city);
    L.circleMarker(ll, { radius: 7, color: "#ffffff", weight: 2, fillColor: "#1f6feb", fillOpacity: 0.9 }).bindPopup(popup).addTo(activeMap);
  }
  if (bounds.length === 1) activeMap.setView(bounds[0], zoom || 15);
  else activeMap.fitBounds(bounds, { padding: [30, 30] });
}

// safeURL keeps only http(s) links: listing URLs come from scraped sites.
const safeURL = (u) => (/^https?:\/\//i.test(u || "") ? u : null);
const extLink = (u, text) => safeURL(u) && h("a", { href: safeURL(u), target: "_blank", rel: "noopener noreferrer" }, text);

const detailHref = (l) => "#/listing/" + encodeURIComponent(l.source) + "/" + encodeURIComponent(l.id);

function parseHash() {
  const raw = location.hash.replace(/^#/, "") || "/";
  const [path, query] = raw.split("?");
  return { path, params: new URLSearchParams(query || "") };
}

function setListHash(params) {
  for (const [k, v] of [...params]) if (!v) params.delete(k);
  location.hash = "#/" + (params.toString() ? "?" + params : "");
}

// routeGen changes on every navigation so timers of an old page stop. Every
// render function gets the gen it started under and returns without touching
// the page after an await if the route changed meanwhile (stale).
let routeGen = 0;
const stale = (gen) => gen !== routeGen;

async function route() {
  clearMap();
  const gen = ++routeGen;
  const { path, params } = parseHash();
  const listing = path.match(/^\/listing\/([^/]+)\/(.+)$/);
  const watch = path.match(/^\/watches\/(.+)$/);
  const section = listing ? "listings" : (path.match(/^\/(watches|notifications|monitor|applications|stats)/) || [, "listings"])[1];
  for (const a of document.querySelectorAll("nav.main a")) a.setAttribute("aria-current", a.dataset.section === section ? "page" : "false");
  try {
    if (listing) await renderDetail(gen, decodeURIComponent(listing[1]), decodeURIComponent(listing[2]));
    else if (watch) await renderWatch(gen, decodeURIComponent(watch[1]));
    else if (path === "/watches") await renderWatches(gen);
    else if (path === "/notifications") await renderNotifications(gen, params);
    else if (path === "/monitor") await renderMonitor(gen);
    else if (path === "/applications") await renderApplications(gen);
    else if (path === "/stats") await renderStats(gen, params);
    else await renderList(gen, params);
  } catch (err) {
    if (gen === routeGen) app.replaceChildren(h("div", { class: "error" }, err.message));
  }
}

const dl = (rows) => h("dl", {}, rows.filter(Boolean).map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]));
const badge = (text, kind) => h("span", { class: "badge" + (kind ? " " + kind : "") }, text);
const notConfigured = () => h("div", { class: "empty" },
  "No monitor config loaded. Start the server with ", h("code", {}, "funda serve --config monitor.yaml"),
  " (add ", h("code", {}, "--watch"), " to also run the monitor).");

function watchFilters(w) {
  return [
    ["Source", w.source], ["Category", w.category], ["Cities", w.cities.join(", ")],
    w.postcodes.length && ["Postcodes", w.postcodes.join(", ")],
    ["Max price", w.max_price > 0 ? fmtPrice(w.max_price) : "any"],
    ["Min area", w.min_area > 0 ? fmtArea(w.min_area) : "any"],
    ["Min bedrooms", w.min_bedrooms || "any"],
    w.max_flood_depth != null && ["Max flood depth", w.max_flood_depth + " m"],
    w.show_flood && w.max_flood_depth == null && ["Flood", "shown in alerts"],
    w.min_safety != null && ["Min safety", w.min_safety + "/9"],
    w.show_area && w.min_safety == null && ["Neighbourhood", "shown in alerts"],
    ["Notify", w.notify.map((p) => p.name + " (" + p.type + ")").join(", ") || "nobody"],
  ];
}

function countBadges(counts) {
  const kinds = { sent: "good", failed: "bad", pending: "warn", sending: "warn", skipped: "" };
  const keys = Object.keys(counts).sort();
  if (!keys.length) return badge("no alerts yet");
  return keys.map((k) => [badge(counts[k] + " " + k, kinds[k]), " "]);
}

async function renderWatches(gen) {
  app.replaceChildren(h("div", { class: "empty" }, "Loading…"));
  const list = await api("watches");
  if (stale(gen)) return;
  if (!list.configured) return app.replaceChildren(notConfigured());
  if (!list.watches.length) return app.replaceChildren(h("div", { class: "empty" }, "The config at ", h("code", {}, list.config_path), " has no watches."));
  app.replaceChildren(
    h("p", { class: "muted" }, "Watches from ", h("code", {}, list.config_path)),
    h("div", { class: "grid" }, list.watches.map((w) => h("div", { class: "card" },
      h("h2", {}, h("a", { href: "#/watches/" + encodeURIComponent(w.name) }, w.name)),
      h("p", {}, w.initialized ? badge("initialized", "good") : badge("not checked yet", "warn"), " ", countBadges(w.notifications)),
      dl(watchFilters(w)),
      h("div", { class: "links" },
        h("a", { href: "#/watches/" + encodeURIComponent(w.name) }, "Current matches →"),
        h("a", { href: "#/notifications?watch=" + encodeURIComponent(w.name) }, "Alerts →"))))));
}

async function renderWatch(gen, name) {
  app.replaceChildren(h("div", { class: "empty" }, "Loading…"));
  const [list, matches] = await Promise.all([api("watches"), api("watches/" + encodeURIComponent(name) + "/matches")]);
  if (stale(gen)) return;
  const w = list.watches.find((x) => x.name === name);
  const head = h("div", { class: "card" },
    h("p", {}, h("a", { href: "#/watches" }, "← All watches")),
    h("h2", {}, name), dl(watchFilters(w)),
    h("p", { class: "muted" }, "Active listings that pass the filters now. Baseline: known before the watch's first check. Applied listings get no more alerts."));
  if (!matches.items.length) {
    return app.replaceChildren(head, h("div", { class: "empty" }, "No active listings match this watch right now."));
  }
  const table = listTable(matches.items, [
    { title: "Alerts", cell: (m) => [
      m.applied_at ? badge("applied", "good") : m.last_notified_at ? badge("alerted", "good") : badge("not alerted", "warn"),
      m.baseline && [" ", badge("baseline")]] },
    { title: "Last alert", cell: (m) => (m.last_notified_at ? fmtDate(m.last_notified_at) : "–") },
  ]);
  const mapEl = h("div", { class: "map small" });
  app.replaceChildren(head,
    h("p", { class: "muted" }, (matches.total ?? matches.items.length) + " match(es)" + (matches.truncated ? ", showing the cheapest " + matches.items.length : "")),
    table, h("div", { class: "card" }, h("h3", {}, "Map"), mapEl));
  drawMap(mapEl, matches.items);
}

function eventLabel(j) {
  if (j.event_type === "price_drop") {
    const [from, to] = j.event_key.split("-to-").map(Number);
    return "price drop " + fmtPrice(from) + " → " + fmtPrice(to);
  }
  return EVENT_LABELS[j.event_type] || j.event_type.replaceAll("_", " ");
}

const EVENT_LABELS = { new_match: "new match", reopened: "back on the market", auto_applied: "applied automatically", auto_apply: "auto-apply attempt", auto_apply_skipped: "not applied automatically", auto_apply_failed: "automatic application failed" };

// Auto-apply attempts are tracked as jobs of the "auto_apply" provider:
// show them as funda's own action, with "applied" for success.
const isAutoJob = (j) => j.provider === "auto_apply";
const jobStatus = (j) => (isAutoJob(j) ? { sent: "applied", sending: "applying" }[j.status] || j.status : j.status);

async function renderNotifications(gen, params) {
  app.replaceChildren(h("div", { class: "empty" }, "Loading…"));
  const query = new URLSearchParams();
  for (const k of ["watch", "status", "limit", "offset"]) if (params.get(k)) query.set(k, params.get(k));
  const [list, page] = await Promise.all([api("watches"), api("notifications?" + query)]);
  if (stale(gen)) return;
  const setParams = (next) => {
    for (const [k, v] of [...next]) if (!v) next.delete(k);
    location.hash = "#/notifications" + (next.toString() ? "?" + next : "");
  };
  const select = (name, options) => {
    const el = h("select", { name, onchange: () => { const next = new URLSearchParams(params); next.set(name, el.value); next.delete("offset"); setParams(next); } },
      options.map(([v, label]) => h("option", { value: v }, label)));
    el.value = params.get(name) || "";
    return el;
  };
  const bar = h("div", { class: "toolbar" },
    h("div", { class: "tabs" },
      select("watch", [["", "All watches"], ...list.watches.map((w) => [w.name, w.name])]),
      select("status", [["", "Any status"], ["sent", "Sent"], ["failed", "Failed"], ["pending", "Pending"], ["sending", "Sending"], ["skipped", "Skipped"]])),
    h("span", { class: "muted" }, page.items.length ? `Showing ${page.offset + 1}–${page.offset + page.items.length}` : ""));
  if (!page.items.length) return app.replaceChildren(bar, h("div", { class: "empty" }, "No alerts yet."));
  const kinds = { sent: "good", failed: "bad", pending: "warn", sending: "warn", skipped: "" };
  const rows = page.items.map((j) => h("tr", {},
    h("td", {}, fmtDate(j.created_at)),
    h("td", {}, j.watch),
    h("td", {}, isAutoJob(j) ? h("span", { class: "muted" }, "funda (auto-apply)") : j.provider),
    h("td", {}, eventLabel(j)),
    h("td", { class: "addr" }, h("a", { href: detailHref({ source: j.source, id: j.listing_id }) }, j.address || j.listing_id), " ", h("span", { class: "muted" }, j.city)),
    h("td", { class: "num" }, fmtPrice(j.price)),
    h("td", {}, j.energy_label || h("span", { class: "muted" }, "–")),
    h("td", {}, badge(jobStatus(j), kinds[j.status])),
    h("td", { class: "num" }, j.attempts),
    h("td", { class: "err", title: j.last_error || "" }, j.last_error || "")));
  const goto = (off) => () => { const next = new URLSearchParams(params); next.set("offset", String(off)); setParams(next); };
  app.replaceChildren(bar,
    h("table", {}, h("thead", {}, h("tr", {}, ["Queued", "Watch", "Provider", "Event", "Listing", "Price", "Energy", "Status", "Tries", "Error"].map((t) => h("th", {}, t)))), h("tbody", {}, rows)),
    h("div", { class: "pager" },
      h("button", { disabled: page.offset === 0, onclick: goto(Math.max(0, page.offset - page.limit)) }, "← Newer"),
      h("button", { disabled: page.next_offset === null, onclick: page.next_offset !== null ? goto(page.next_offset) : undefined }, "Older →")));
}

// renderMonitor shows the monitor state and refreshes it every 10 seconds
// while the same monitor page stays open, also after a failed fetch.
async function renderMonitor(gen) {
  try {
    await drawMonitor(gen);
  } catch (err) {
    if (stale(gen)) return;
    const note = document.getElementById("monitor-refresh");
    const text = "Last refresh failed (" + err.message + "), retrying in 10 seconds.";
    if (note) {
      note.textContent = text;
      note.className = "err";
    } else {
      app.replaceChildren(h("div", { class: "error" }, text));
    }
  } finally {
    if (!stale(gen)) setTimeout(() => { if (!stale(gen)) renderMonitor(gen); }, 10000);
  }
}

async function drawMonitor(gen) {
  const st = await api("monitor");
  if (stale(gen)) return;
  const cards = [];
  cards.push(h("div", { class: "card" }, h("h3", {}, "Monitor"),
    !st.configured && notConfigured(),
    dl([
      st.configured && ["Config", h("code", {}, st.config_path)],
      st.configured && ["Interval", st.interval],
      st.configured && ["Watches", st.watches],
      ["Check lock", st.check_lock.held ? [badge("a check is running", "warn"), " until " + fmtDate(st.check_lock.expires_at)] : badge("free")],
      st.heartbeat_at && ["Last successful check", fmtDate(st.heartbeat_at)],
    ])));
  const run = st.in_process;
  if (run) {
    cards.push(h("div", { class: "card" }, h("h3", {}, "Watch loop in this server"),
      dl([
        ["State", run.check_running ? badge("checking now", "warn") : badge("waiting", "good")],
        ["Alerts", run.notify ? "sent" : "off (--no-notify)"],
        ["Checks run", run.cycles],
        ["Last started", fmtDate(run.last_started_at)],
        ["Last finished", fmtDate(run.last_finished_at)],
        run.last_duration && ["Last duration", run.last_duration],
        ["Last result", run.cycles ? (run.last_error ? h("span", { class: "err" }, run.last_error) : badge("ok", "good")) : "–"],
        ["Next check", fmtDate(run.next_run_at)],
      ])));
  } else {
    cards.push(h("div", { class: "card" }, h("h3", {}, "Watch loop"),
      h("p", { class: "muted" }, "This server does not run the monitor. Start it with ", h("code", {}, "funda serve --watch"),
        ", or run ", h("code", {}, "funda watch"), " separately; the check lock above shows when it is working.")));
  }
  const ag = st.agent;
  if (ag) {
    const recent = ag.last_poll && Date.now() - new Date(ag.last_poll) < 5 * 60 * 1000;
    cards.push(h("div", { class: "card" }, h("h3", {}, "Agent"),
      dl([
        ["State", !ag.last_poll ? badge("never connected", "warn") : recent ? badge("connected", "good") : badge("offline", "warn")],
        ag.last_poll && ["Last check-in", fmtDate(ag.last_poll)],
        ["Waiting applications", ag.waiting],
        ag.waiting > 0 && ag.oldest_waiting && ["Oldest queued", fmtDate(ag.oldest_waiting)],
        ag.offline_alerted && ["Offline alert", "sent"],
      ]),
      h("p", { class: "muted" }, "Automatic applications run on the desktop where ", h("code", {}, "funda agent"), " runs.")));
  }
  app.replaceChildren(h("div", { class: "grid" }, cards), h("p", { class: "muted", id: "monitor-refresh" }, "Refreshes every 10 seconds."));
}

// ---------- market statistics ----------

const STAT_FILTERS = ["source", "category", "city", "postcode", "by", "from", "to", "segment", "metric", "chart"];
const STAT_METRICS = [["on_market", "On market"], ["new", "New"], ["left", "Left"], ["median_price", "Median price (new)"], ["median_price_per_m2", "Median €/m² (new)"],
  ["available", "Available (period end)"], ["under_option", "Under option (period end)"], ["taken", "Taken"], ["median_days_to_taken", "Median days to taken"],
  ["months_of_supply", "Months of supply"], ["price_cuts", "Price cuts"], ["median_price_cut_pct", "Median price cut"], ["median_days_to_cut", "Median days to first cut"],
  ["median_price_listed", "Median price (listed)"], ["reopened", "Reopened"], ["relisted", "Relisted"],
  ["median_service_cost", "Median service costs (new)"], ["median_required_income", "Median required income (new)"]];
// Status metrics have no value before the status history started.
const STATUS_METRICS = ["available", "under_option", "taken", "median_days_to_taken", "months_of_supply", "reopened", "relisted"];
// Metrics that are missing, not zero, when nothing was measured: a gap.
const GAP_METRICS = ["months_of_supply"];
// What a gap means, per metric (default: no priced new listings).
const GAP_TEXT = { median_days_to_taken: "nothing taken", months_of_supply: "nothing taken", median_price_cut_pct: "no price cuts",
  median_days_to_cut: "no first cuts", median_price_listed: "no priced listings", median_service_cost: "no rental details", median_required_income: "no rental details" };

// statFormat formats a metric's values for the chart.
function statFormat(metric) {
  if (metric === "median_days_to_taken" || metric === "median_days_to_cut") return (n) => Math.round(n) + " days";
  if (metric === "months_of_supply") return (n) => n.toFixed(1) + " mo";
  if (metric === "median_price_cut_pct") return (n) => n.toFixed(1) + "%";
  if (metric.startsWith("median")) return (n) => euro.format(n);
  return (n) => Math.round(n).toLocaleString("nl-NL");
}

async function renderStats(gen, params) {
  if (!sourcesCache || !citiesCache) {
    const [sources, cities] = await Promise.all([sourcesCache || api("sources"), citiesCache || api("cities")]);
    [sourcesCache, citiesCache] = [sources, cities];
    if (stale(gen)) return;
  }
  if (!params.get("category")) params.set("category", "rent");
  const query = new URLSearchParams();
  for (const k of STAT_FILTERS) if (k !== "metric" && k !== "chart" && params.get(k)) query.set(k, params.get(k));
  const results = h("section", { class: "results" }, h("div", { class: "empty" }, "Loading…"));
  app.replaceChildren(h("div", { class: "layout" }, statsForm(params), results));
  const rep = await api("stats?" + query);
  if (stale(gen)) return;
  summary.textContent = rep.listings + " listings" + (rep.data_from ? ", synced " + rep.data_from + " to " + rep.data_to : "");
  if (!rep.periods.length) {
    results.replaceChildren(h("div", { class: "empty" }, "No data for these filters. Statistics come from ", h("code", {}, "funda sync"), " history and grow with every sync."));
    return;
  }
  const metric = STAT_METRICS.some(([k]) => k === params.get("metric")) ? params.get("metric") : "on_market";
  const prices = rep.category !== "all";
  const money = (n) => (n > 0 ? fmtPrice(n) : "–");
  const head = ["Period", "On market", "New", "Left", "Syncs"].concat(prices ? ["Median price (new)", "Median €/m²"] : []);
  const table = h("table", {},
    h("thead", {}, h("tr", {}, head.map((t, i) => h("th", { class: i ? "num" : undefined }, t)))),
    h("tbody", {}, rep.periods.slice().reverse().map((p) => h("tr", {},
      h("td", {}, p.period), h("td", { class: "num" }, p.on_market), h("td", { class: "num" }, p.new), h("td", { class: "num" }, p.left),
      h("td", { class: "num" }, p.sync_days),
      prices && h("td", { class: "num" }, money(p.median_price)), prices && h("td", { class: "num" }, money(p.median_price_per_m2))))));
  const kind = params.get("chart") === "bar" ? "bar" : "line";
  const switchChart = (v) => () => {
    params.set("chart", v);
    for (const [k, val] of [...params]) if (!val) params.delete(k);
    location.hash = "#/stats?" + params;
  };
  const where = (rep.cities.length ? rep.cities.join(", ") : "all cities") + (rep.postcodes.length ? " · postcodes " + rep.postcodes.join(", ") : "");
  results.replaceChildren(
    h("div", { class: "toolbar" }, h("span", { class: "muted" }, `${rep.category} listings in ${where}, by ${rep.by}`),
      h("div", { class: "tabs" },
        h("button", { "aria-pressed": kind === "line" ? "true" : "false", onclick: switchChart("line") }, "Line"),
        h("button", { "aria-pressed": kind === "bar" ? "true" : "false", onclick: switchChart("bar") }, "Bar"))),
    statsChart(rep.periods, metric, statFormat(metric), STAT_METRICS.find(([k]) => k === metric)[1], kind),
    table,
    h("p", { class: "muted" }, "On market: listed at any time in the period. New: first seen by sync then (not counting a source's first full sync). Left: last seen then, gone since. Syncs: days with a sync; after a gap, new and left pile up on the next sync. Prices: new listings with fetched details.",
      rep.postcodes.length ? " Postcode filter: only listings with fetched details have a postcode." : ""),
    statusTable(rep),
    marketTable(rep, prices),
    ...[rep.category === "rent" && rentTable(rep), segmentTable(rep, prices)].filter(Boolean));
}

// statsTable is a table of rows (arrays of cells) under a heading, with a
// note below; the first column is left-aligned.
function statsTable(title, head, rows, note) {
  return h("div", {}, h("h3", {}, title),
    h("table", {},
      h("thead", {}, h("tr", {}, head.map((t, i) => h("th", { class: i ? "num" : undefined }, t)))),
      h("tbody", {}, rows.map((r) => h("tr", {}, r.map((v, i) => h("td", { class: i ? "num" : undefined }, v)))))),
    h("p", { class: "muted" }, note));
}

// marketTable shows price cuts, listed prices, how listings left and
// listings back on the market.
function marketTable(rep, prices) {
  const head = ["Period", "Price cuts (median)", "Days to first cut"].concat(prices ? ["Median price (listed)"] : [], ["Left: taken / available / unchecked", "Reopened", "Relisted"]);
  const rows = rep.periods.slice().reverse().map((p) => [p.period,
    p.price_cuts ? `${p.price_cuts} (${p.median_price_cut_pct.toFixed(1)}%)` : "0",
    p.cut_timed ? `${Math.round(p.median_days_to_cut)} (${p.cut_timed})` : "–"]
    .concat(prices ? [p.median_price_listed > 0 ? fmtPrice(p.median_price_listed) : "–"] : [],
      [`${p.left_taken} / ${p.left_available} / ${p.left_unchecked}`, p.status_tracked ? p.reopened : "–", p.status_tracked ? p.relisted : "–"]));
  return statsTable("Market", head, rows, "Price cuts: drops the monitor recorded in the period (only listings it refreshes have them), median size in brackets. Days to first cut: first seen to first drop, for listings new since the first full sync (count in brackets)." +
    (prices ? " Median price (listed): listings on the market on the period's last day, at their latest known price." : "") +
    " Left, by last known status before leaving: under option, rented or sold (taken); available (let or sold between two checks, or withdrawn); never checked. Reopened: available again after under option, rented or sold. Relisted: available again after it was confirmed removed.");
}

// rentTable shows the median rental costs of new listings.
function rentTable(rep) {
  const money = (n) => (n > 0 ? fmtPrice(n) : "–");
  return statsTable("Rental costs", ["Period", "Service costs", "Deposit", "Required income"],
    rep.periods.slice().reverse().map((p) => [p.period, money(p.median_service_cost), money(p.median_deposit), money(p.median_required_income)]),
    "Medians over the period's new listings with fetched rental details. Required income is per year.");
}

// segmentTable shows the report range split by the chosen segment.
function segmentTable(rep, prices) {
  if (!rep.segment_by) return null;
  const head = ["Segment", "Listings"].concat(prices ? ["Median price"] : [], ["Taken", "Days to taken (median / avg)", "Price cut (median)"]);
  const rows = (rep.segments || []).map((s) => [s.segment, s.listings]
    .concat(prices ? [s.median_price > 0 ? fmtPrice(s.median_price) : "–"] : [],
      [s.taken, s.taken_timed ? `${Math.round(s.median_days_to_taken)} / ${s.avg_days_to_taken.toFixed(1)} (${s.taken_timed})` : "–",
        s.price_cut ? `${s.price_cut} (${s.median_price_cut_pct.toFixed(1)}%)` : "0"]));
  return statsTable(`By ${rep.segment_by}, ${rep.from} to ${rep.to}`, head, rows,
    "Listings: on the market at any time in the range; unknown: no fetched details. Taken and days to taken as in the status table. Price cut: listings with a recorded drop in the range." +
    (rep.segment_by === "energy" ? " One group per letter: A holds A+ to A++++ and A1 to A4." : "") +
    (rep.segment_by === "bedrooms" ? " 0: a studio, or a page that did not say." : ""));
}

// statusTable shows the status history: listings on the market at each
// period's end by last known status, listings taken (available, then under
// option, rented or sold) and how long that took.
function statusTable(rep) {
  const intro = h("h3", {}, "Status");
  const cover = h("p", { class: "muted" }, `${rep.status_known} of ${rep.listings} listings checked at least once${rep.status_since ? ", history since " + rep.status_since : ""}. Check more listing pages with `,
    h("code", {}, "funda stats build --city CITY"), "; the monitor records statuses for its watches too.");
  if (!rep.status_known) return h("div", {}, intro, cover);
  const days = (p) => (p.taken_timed ? `${Math.round(p.median_days_to_taken)} / ${p.avg_days_to_taken.toFixed(1)} (${p.taken_timed})` : "–");
  const head = ["Period", "Available", "Under option", "Rented/sold", "Unknown", "Taken (gone)", "Days to taken (median / avg)", "Months of supply"];
  return h("div", {}, intro, cover,
    h("table", {},
      h("thead", {}, h("tr", {}, head.map((t, i) => h("th", { class: i ? "num" : undefined }, t)))),
      h("tbody", {}, rep.periods.slice().reverse().map((p) => h("tr", {},
        h("td", {}, p.period),
        p.status_tracked
          ? [p.available, p.under_option, p.rented_or_sold, p.unknown, `${p.taken} (${p.taken_gone})`, days(p), p.months_of_supply ? p.months_of_supply.toFixed(1) : "–"].map((v) => h("td", { class: "num" }, v))
          : [0, 1, 2, 3, 4, 5, 6].map(() => h("td", { class: "num muted" }, "–")))))),
    h("p", { class: "muted" }, "Available, under option, rented/sold and unknown: listings on the market on the period's last day, by last known status (unknown: never checked, or the check failed or showed an unrecognised status). Taken: seen available, then under option, rented or sold in the period, or gone from the listings after last seen available (gone; a withdrawn home looks the same). – : before the status history started. Days to taken: first seen to taken, for listings new since the first full sync (count in brackets); only as precise as how often statuses are checked. Months of supply: available at the period's end over taken per month; lower is a tighter market."));
}

// statsChart draws one metric per period as a line (2px over a light area)
// or as bars (at most 24px wide, rounded top), with hairline gridlines and a
// tooltip that snaps to the nearest period (pointer or arrow keys): a
// crosshair on the line, the hovered bar lit. A median with no priced new
// listing is missing, not zero: a gap in the line, no bar. The table holds
// every value.
function statsChart(periods, metric, fmt, name, kind) {
  const NS = "http://www.w3.org/2000/svg";
  const svg = (tag, attrs, text) => {
    const el = document.createElementNS(NS, tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, String(v));
    if (text !== undefined) el.textContent = text;
    return el;
  };
  const bars = kind === "bar";
  const gaps = metric.startsWith("median") || GAP_METRICS.includes(metric);
  const statusMetric = STATUS_METRICS.includes(metric);
  const values = periods.map((p) => ((statusMetric && !p.status_tracked) || (gaps && !(p[metric] > 0)) ? null : p[metric] || 0));
  const top = niceMax(Math.max(1, ...values.filter((v) => v !== null)));
  const ticks = [0, 1, 2, 3, 4].map((k) => (top * k) / 4);
  const W = 900, H = 240;
  const pad = { l: 16 + 7 * Math.max(...ticks.map((v) => fmt(v).length)), r: 20, t: 14, b: 28 };
  const pw = W - pad.l - pad.r, ph = H - pad.t - pad.b;
  // Bars sit in equal slots; line points run edge to edge.
  const x = bars ? (i) => pad.l + (pw * (i + 0.5)) / periods.length
    : (i) => pad.l + (periods.length === 1 ? pw / 2 : (pw * i) / (periods.length - 1));
  const y = (v) => pad.t + ph - (ph * v) / top;
  const chart = svg("svg", { viewBox: `0 0 ${W} ${H}`, class: "stats-chart", role: "img", tabindex: 0,
    "aria-label": `${name} per period, from ${periods[0].period} to ${periods[periods.length - 1].period}; values in the table below` });
  for (const v of ticks) {
    chart.append(svg("line", { x1: pad.l, x2: W - pad.r, y1: y(v), y2: y(v), class: "stats-grid" }));
    chart.append(svg("text", { x: pad.l - 8, y: y(v) + 4, "text-anchor": "end", class: "stats-label" }, fmt(v)));
  }
  const every = Math.ceil(periods.length / 10);
  periods.forEach((p, i) => {
    if (i % every) return;
    const px = x(i);
    const anchor = px - pad.l < 40 ? "start" : W - pad.r - px < 40 ? "end" : "middle";
    chart.append(svg("text", { x: anchor === "start" ? Math.max(4, px - 6) : anchor === "end" ? Math.min(W - 4, px + 6) : px, y: H - 8, "text-anchor": anchor, class: "stats-label" }, p.period));
  });
  const pts = values.map((v, i) => [x(i), v === null ? null : y(v)]);
  const barEls = [];
  if (bars) {
    const bw = Math.max(2, Math.min(24, (pw / periods.length) * 0.7));
    pts.forEach(([px, py]) => {
      const hgt = py === null ? 0 : y(0) - py, r = Math.min(4, bw / 2, hgt);
      const l = px - bw / 2, rr = px + bw / 2, b = y(0);
      // rounded data end, square at the baseline
      const d = hgt <= 0 ? "" : `M${l} ${b} L${l} ${py + r} Q${l} ${py} ${l + r} ${py} L${rr - r} ${py} Q${rr} ${py} ${rr} ${py + r} L${rr} ${b} Z`;
      const el = svg("path", { d, class: "stats-bar" });
      barEls.push(el);
      chart.append(el);
    });
  } else {
    // one path per run of known values; a lone value gets a dot
    let run = [];
    const flush = () => {
      if (run.length > 1) {
        const d = run.map(([px, py], k) => (k ? "L" : "M") + px.toFixed(1) + " " + py.toFixed(1)).join(" ");
        chart.append(svg("path", { d: `${d} L${run[run.length - 1][0].toFixed(1)} ${y(0)} L${run[0][0].toFixed(1)} ${y(0)} Z`, class: "stats-area" }));
        chart.append(svg("path", { d, class: "stats-line" }));
      } else if (run.length === 1) {
        chart.append(svg("circle", { cx: run[0][0], cy: run[0][1], r: 4, class: "stats-dot" }));
      }
      run = [];
    };
    pts.forEach((pt) => (pt[1] === null ? flush() : run.push(pt)));
    flush();
  }
  const cross = svg("line", { y1: pad.t, y2: pad.t + ph, class: "stats-cross", visibility: "hidden" });
  const dot = svg("circle", { r: 4.5, class: "stats-dot", visibility: "hidden" });
  if (!bars) chart.append(cross, dot);
  const tip = h("div", { class: "stats-tip", hidden: true });
  const card = h("div", { class: "card stats-card" }, chart, tip);
  let current = -1;
  const show = (i) => {
    current = Math.max(0, Math.min(periods.length - 1, i));
    const [px, py] = pts[current];
    const ty = py === null ? y(0) : py;
    for (const k of ["x1", "x2"]) cross.setAttribute(k, px);
    cross.setAttribute("visibility", "visible");
    dot.setAttribute("cx", px);
    dot.setAttribute("cy", ty);
    dot.setAttribute("visibility", py === null ? "hidden" : "visible");
    barEls.forEach((el, k) => el.classList.toggle("active", k === current));
    const p = periods[current];
    tip.replaceChildren(h("strong", {}, p.period),
      h("span", {}, name + ": " + (values[current] !== null ? fmt(values[current]) : statusMetric && !p.status_tracked ? "before the status history" : GAP_TEXT[metric] || "no priced new listings")),
      h("span", { class: "muted" }, `new ${p.new} · left ${p.left} · syncs ${p.sync_days}`));
    tip.hidden = false;
    const box = chart.getBoundingClientRect(), scale = box.width / W;
    const left = px * scale, right = box.width - left;
    tip.style.left = right < 200 ? "" : left + 14 + "px";
    tip.style.right = right < 200 ? right + 14 + "px" : "";
    tip.style.top = Math.max(0, ty * scale - 30) + "px";
  };
  const hide = () => {
    cross.setAttribute("visibility", "hidden");
    dot.setAttribute("visibility", "hidden");
    barEls.forEach((el) => el.classList.remove("active"));
    tip.hidden = true;
  };
  chart.addEventListener("pointermove", (e) => {
    const box = chart.getBoundingClientRect();
    const vx = ((e.clientX - box.left) / box.width) * W;
    let best = 0;
    pts.forEach(([px], i) => { if (Math.abs(px - vx) < Math.abs(pts[best][0] - vx)) best = i; });
    show(best);
  });
  chart.addEventListener("pointerleave", hide);
  chart.addEventListener("blur", hide);
  chart.addEventListener("focus", () => show(current < 0 ? pts.length - 1 : current));
  chart.addEventListener("keydown", (e) => {
    if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
      e.preventDefault();
      show((current < 0 ? pts.length - 1 : current) + (e.key === "ArrowLeft" ? -1 : 1));
    }
  });
  return card;
}

// niceMax rounds a maximum up to 1, 2, 2.5 or 5 times a power of ten, so
// four gridlines land on round numbers.
function niceMax(v) {
  const p = Math.pow(10, Math.floor(Math.log10(v)));
  for (const m of [1, 2, 2.5, 5, 10]) if (v <= m * p) return m * p;
  return 10 * p;
}

function statsForm(params) {
  const input = (name, attrs) => h("input", { name, value: params.get(name) || "", ...attrs });
  const select = (name, options) => {
    const el = h("select", { name }, options.map(([v, label]) => h("option", { value: v }, label)));
    el.value = params.get(name) || options[0][0];
    return el;
  };
  const form = h("form", { class: "filters", onsubmit: (e) => {
    e.preventDefault();
    const next = new URLSearchParams(new FormData(form));
    for (const [k, v] of [...next]) if (!v) next.delete(k);
    location.hash = "#/stats" + (next.toString() ? "?" + next : "");
  } },
    h("label", {}, "Category", select("category", [["rent", "Rent"], ["buy", "Buy"], ["newbuild", "New build"], ["all", "All"]])),
    h("label", {}, "Source", select("source", [["", "All sources"], ...sourcesCache.map((s) => [s.key, s.key])])),
    h("label", {}, "Cities", input("city", { list: "stats-city-list", placeholder: "utrecht,amstelveen" }),
      h("datalist", { id: "stats-city-list" }, citiesCache.map((c) => h("option", { value: c.city }, c.listings + " listings")))),
    h("label", {}, "Postcode areas", input("postcode", { placeholder: "35,1181-1189" })),
    h("label", {}, "Per", select("by", [["day", "Day"], ["month", "Month"], ["year", "Year"]])),
    h("div", { class: "row" },
      h("label", {}, "From", input("from", { placeholder: "2026-11" })),
      h("label", {}, "To", input("to", { placeholder: "latest" }))),
    h("label", {}, "Split by", select("segment", [["", "Nothing"], ["price", "Price"], ["area", "Living area"], ["bedrooms", "Bedrooms"], ["energy", "Energy label"], ["postcode", "Postcode area"]])),
    h("label", {}, "Chart", select("metric", STAT_METRICS)),
    h("input", { type: "hidden", name: "chart", value: params.get("chart") || "" }),
    h("button", { class: "primary", type: "submit" }, "Show"),
    h("button", { type: "button", onclick: () => (location.hash = "#/stats") }, "Reset"));
  return form;
}

async function renderList(gen, params) {
  // Each cache loads on its own: other pages fill sourcesCache only.
  if (!sourcesCache || !citiesCache) {
    const [sources, cities] = await Promise.all([sourcesCache || api("sources"), citiesCache || api("cities")]);
    [sourcesCache, citiesCache] = [sources, cities];
    if (stale(gen)) return;
  }
  const total = citiesCache.reduce((n, c) => n + c.listings, 0);
  summary.textContent = total + " listings in " + citiesCache.length + " cities";

  const view = params.get("view") || "table";
  const query = new URLSearchParams();
  for (const k of FILTERS) if (k !== "view" && params.get(k)) query.set(k, params.get(k));
  const results = h("section", { class: "results" }, h("div", { class: "empty" }, "Loading…"));
  app.replaceChildren(h("div", { class: "layout" }, filterForm(params), results));

  const page = await api("listings?" + query);
  if (stale(gen)) return;
  const offset = page.offset;
  const switchView = (v) => () => { params.set("view", v); setListHash(params); };
  const toolbar = h("div", { class: "toolbar" },
    h("span", { class: "muted" }, page.items.length ? `Showing ${offset + 1}–${offset + page.items.length}` : "No results"),
    h("div", { class: "tabs" },
      h("button", { "aria-pressed": view === "table" ? "true" : "false", onclick: switchView("table") }, "Table"),
      h("button", { "aria-pressed": view === "map" ? "true" : "false", onclick: switchView("map") }, "Map")));

  const goto = (off) => () => { params.set("offset", String(off)); setListHash(params); };
  const pager = h("div", { class: "pager" },
    h("button", { disabled: offset === 0, onclick: goto(Math.max(0, offset - page.limit)) }, "← Previous"),
    h("button", { disabled: page.next_offset === null, onclick: page.next_offset !== null ? goto(page.next_offset) : undefined }, "Next →"));

  if (!page.items.length) {
    results.replaceChildren(toolbar, h("div", { class: "empty" }, "No listings match these filters. Run ", h("code", {}, "funda sync"), " and ", h("code", {}, "funda enrich"), " to add data."));
    return;
  }
  if (view === "map") {
    const mapEl = h("div", { class: "map" });
    results.replaceChildren(toolbar, mapEl, pager);
    drawMap(mapEl, page.items);
    return;
  }
  results.replaceChildren(toolbar, listTable(page.items), pager);
}

function filterForm(params) {
  const input = (name, attrs) => h("input", { name, value: params.get(name) || "", ...attrs });
  const select = (name, options) => {
    const el = h("select", { name }, options.map(([v, label]) => h("option", { value: v }, label)));
    el.value = params.get(name) || "";
    return el;
  };
  const form = h("form", { class: "filters", onsubmit: (e) => {
    e.preventDefault();
    const next = new URLSearchParams(new FormData(form));
    next.delete("offset");
    if (params.get("view")) next.set("view", params.get("view"));
    setListHash(next);
  } },
    h("label", {}, "Source", select("source", [["", "All sources"], ...sourcesCache.map((s) => [s.key, s.key])])),
    h("label", {}, "Category", select("category", [["", "All"], ["rent", "Rent"], ["buy", "Buy"], ["newbuild", "New build"]])),
    h("label", {}, "City", input("city", { list: "city-list", placeholder: "utrecht" }),
      h("datalist", { id: "city-list" }, citiesCache.map((c) => h("option", { value: c.city }, c.listings + " listings")))),
    h("label", {}, "Postcode", input("postcode", { placeholder: "3511,3512AB,1181-1189" })),
    h("div", { class: "row" },
      h("label", {}, "Min price", input("min_price", { type: "number", min: 0, step: 50 })),
      h("label", {}, "Max price", input("max_price", { type: "number", min: 0, step: 50 }))),
    h("div", { class: "row" },
      h("label", {}, "Min m²", input("min_area", { type: "number", min: 0 })),
      h("label", {}, "Bedrooms", input("min_bedrooms", { type: "number", min: 0 }))),
    h("label", {}, "Details", select("details", [["", "Any"], ["fetched", "Fetched only"], ["unfetched", "Not fetched"]])),
    h("label", {}, "Removed listings", select("removed", [["", "Hide"], ["include", "Show too"], ["only", "Only removed"]])),
    h("label", {}, "Per page", select("limit", [["", "50"], ["100", "100"], ["250", "250"], ["500", "500"]])),
    h("button", { class: "primary", type: "submit" }, "Search"),
    h("button", { type: "button", onclick: () => setListHash(new URLSearchParams()) }, "Reset"));
  return form;
}

// listTable renders listings; extra adds columns as {title, cell(l)}.
function listTable(items, extra = []) {
  const rows = items.map((l) => h("tr", { onclick: () => (location.hash = detailHref(l)) },
    h("td", {}, l.source),
    h("td", { class: "addr", title: title(l) }, h("a", { href: detailHref(l), onclick: (e) => e.stopPropagation() }, title(l))),
    h("td", {}, l.city),
    h("td", {}, fmtPostcode(l.postal_code)),
    h("td", {}, l.transaction_type),
    h("td", { class: "num" }, fmtPrice(l.price)),
    h("td", { class: "num" }, fmtArea(l.living_area)),
    h("td", { class: "num" }, l.bedrooms || "–"),
    h("td", {}, l.energy_label || "–"),
    h("td", {}, l.has_details ? statusBadge(l.status) || "" : h("span", { class: "badge" }, "not fetched")),
    extra.map((c) => h("td", {}, c.cell(l))),
    h("td", {}, l.applied_at ? badge("Applied", "good")
      : h("button", { class: "small", title: "Apply to this listing", onclick: (e) => { e.stopPropagation(); applyDialog(l); } }, "Apply"))));
  return h("table", {},
    h("thead", {}, h("tr", {}, ["Source", "Address", "City", "Postcode", "Type"].map((t) => h("th", {}, t)),
      ["Price", "Area", "Bed"].map((t) => h("th", { class: "num" }, t)), h("th", {}, "Energy"), h("th", {}, "Status"),
      extra.map((c) => h("th", {}, c.title)), h("th", {}, ""))),
    h("tbody", {}, rows));
}

async function renderDetail(gen, source, id) {
  app.replaceChildren(h("div", { class: "empty" }, "Loading…"));
  const l = await api("listings/" + encodeURIComponent(source) + "/" + encodeURIComponent(id));
  if (stale(gen)) return;
  const facts = [
    ["Source", l.source], ["ID", l.id], ["Type", l.transaction_type], ["City", l.city],
    ["Postcode", fmtPostcode(l.postal_code)], ["Living area", fmtArea(l.living_area)],
    ["Bedrooms", l.bedrooms || "–"], ["Rooms", l.rooms || "–"], ["Energy label", l.energy_label || "–"],
    ["Status", l.status || "–"], ["First seen", fmtDate(l.first_seen_at)], ["Last seen", fmtDate(l.last_seen_at)],
    ["Details fetched", l.has_details ? fmtDate(l.fetched_at) : "not yet"],
  ];
  if (l.applied_at) facts.push(["Applied", fmtDate(l.applied_at)]);

  const main = h("div", {},
    h("div", { class: "card" },
      h("p", {}, h("a", { href: "#/" }, "← All listings")),
      h("h2", {}, title(l)),
      h("div", { class: "price" }, fmtPrice(l.price)),
      h("dl", {}, facts.map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)])),
      h("div", { class: "links" },
        extLink(l.url, "Open on " + l.source + (l.contact_url === l.url ? " (contact form)" : "") + " ↗"),
        l.contact_url !== l.url && extLink(l.contact_url, "Contact form ↗")),
      applyPanel(l, await sourceInfo(l.source)),
      !l.has_details && h("p", { class: "muted" }, "Fetch details with ", h("code", {}, `funda fetch --source ${l.source} ${l.id}`))));

  if (l.lifecycle) {
    const lc = l.lifecycle;
    main.append(h("div", { class: "card" }, h("h3", {}, "Monitor lifecycle"),
      h("dl", {}, [["Availability", statusBadge(lc.status) || lc.status], ["Last checked", fmtDate(lc.last_checked_at)],
        ["Next check", fmtDate(lc.next_check_at)], ["Removed", fmtDate(lc.removed_at)], ["Generation", lc.generation]]
        .map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]))));
  }
  if (l.price_drops.length) {
    main.append(h("div", { class: "card" }, h("h3", {}, "Price drops"),
      h("dl", {}, l.price_drops.map((d) => [h("dt", {}, fmtDate(d.recorded_at)), h("dd", {}, fmtPrice(d.from) + " → " + fmtPrice(d.to))]))));
  }
  const rd = l.rental_details;
  if (rd) {
    const rows = [["Service costs", rd.service_cost > 0 ? fmtPrice(rd.service_cost) : "–"], ["Deposit", rd.deposit > 0 ? fmtPrice(rd.deposit) : "–"],
      ["Available from", rd.available_from || "–"], ["Required income", rd.required_income > 0 ? fmtPrice(rd.required_income) + " / year" : "–"],
      ["Income rule", rd.income_rule || "–"]];
    main.append(h("div", { class: "card" }, h("h3", {}, "Rental conditions"),
      h("dl", {}, rows.map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)])),
      rd.drawing_urls && rd.drawing_urls.length && h("div", { class: "links" },
        rd.drawing_urls.map((u, i) => extLink(u, "Floor plan " + (i + 1) + " ↗"))),
      rd.raw_conditions && h("pre", { class: "raw" }, rd.raw_conditions)));
  }
  const mapEl = h("div", { class: "map small" });
  app.replaceChildren(h("div", { class: "detail" }, main, h("div", { class: "card" }, h("h3", {}, "Location"), mapEl)));
  drawMap(mapEl, [l], 16);
}

// --- applying ---------------------------------------------------------------

const busy = (btn, text) => { btn.disabled = true; btn.dataset.label = btn.textContent; btn.textContent = text; };
const idle = (btn) => { btn.disabled = false; btn.textContent = btn.dataset.label || btn.textContent; };

// applyPanel: open the prefilled form in Chrome (on the machine running
// funda serve), then record whether it was sent. Applied listings can be
// forgotten, or removed on the site where the source supports it.
// applyDialog opens the apply panel for a listing from a list row.
async function applyDialog(row) {
  const body = h("div", {}, h("p", { class: "muted" }, "Loading…"));
  const dlg = h("dialog", { class: "apply-dialog", onclose: () => dlg.remove() },
    h("div", { class: "row" }, h("h3", {}, title(row)), h("button", { class: "small", onclick: () => dlg.close() }, "Close")),
    body);
  document.body.append(dlg);
  dlg.showModal();
  try {
    const l = await api("listings/" + encodeURIComponent(row.source) + "/" + encodeURIComponent(row.id));
    const src = await sourceInfo(l.source);
    body.replaceChildren(h("p", { class: "muted" }, l.city, " · ", fmtPrice(l.price), " · ", h("a", { href: detailHref(l), onclick: () => dlg.close() }, "details")),
      applyPanel(l, src, () => { dlg.close(); route(); }));
  } catch (e) {
    body.replaceChildren(h("p", { class: "error-inline" }, e.message));
  }
}

// setError shows err as box's one error line, replacing an earlier one.
function setError(box, err) {
  let line = [...box.children].find((c) => c.classList.contains("error-inline"));
  if (!line) box.append(line = h("p", { class: "error-inline" }));
  line.textContent = err.message || String(err);
}

function applyPanel(l, src, onChange = route) {
  const box = h("div", { class: "apply" });
  const show = (...nodes) => box.replaceChildren(...nodes);
  const fail = (err) => setError(box, err);
  const reload = () => onChange();

  if (l.applied_at) {
    const forget = h("button", { onclick: async () => {
      if (!confirm("Forget this application in funda? It stays on the site.")) return;
      busy(forget, "Forgetting…");
      try { await post(`applications/${encodeURIComponent(l.source)}/${encodeURIComponent(l.id)}`, undefined, "DELETE"); reload(); } catch (e) { idle(forget); fail(e); }
    } }, "Forget application");
    const remove = src.withdraw && h("button", { class: "danger", onclick: () => withdraw(l, remove, box, reload) }, "Remove on " + l.source + "…");
    show(h("p", {}, badge("Applied " + fmtDate(l.applied_at), "good")), h("div", { class: "row" }, remove, forget));
    return box;
  }
  if (!l.contact_url && !l.url) return box;
  const start = h("button", { class: "primary", onclick: async () => {
    busy(start, "Opening Chrome…");
    try {
      const res = await post(`apply/${encodeURIComponent(l.source)}/${encodeURIComponent(l.id)}`);
      const finish = async (sent) => {
        try {
          const out = await post(`apply/${encodeURIComponent(l.source)}/${encodeURIComponent(l.id)}/finish`, { sent });
          if (sent) reload(); else show(h("p", { class: "muted" }, "Not recorded. Chrome closed."), start), idle(start);
          return out;
        } catch (e) { fail(e); }
      };
      show(
        limitWarning(res.limit),
        h("p", {}, "Chrome is open at ", extLink(res.target, res.target), ". Check the filled form and send it there yourself."),
        h("details", {}, h("summary", {}, "Message"), h("pre", { class: "raw" }, res.message)),
        h("div", { class: "row" },
          h("button", { class: "primary", onclick: () => finish(true) }, "I sent it"),
          h("button", { onclick: () => finish(false) }, "Not sent, close Chrome")));
    } catch (e) { idle(start); fail(e); }
  } }, "Apply in Chrome");
  const auto = src.auto_apply && h("button", { onclick: async () => {
    if (!confirm(`Send a viewing request for ${title(l)} now, with the details and documents saved in your ${l.source} account?\n\n`
      + "funda first removes requests that can no longer get a viewing: draws that ended more than a day ago without an invitation, listings with no viewings left, and interests where no request was sent.")) return;
    busy(auto, "Applying…");
    try {
      const res = await post(`apply/${encodeURIComponent(l.source)}/${encodeURIComponent(l.id)}/auto`, { dry_run: false });
      if (res.removed.length) alert(`Removed ${res.removed.length} request(s) that could no longer get a viewing.`);
      reload();
    } catch (e) { idle(auto); fail(e); }
  } }, "Apply automatically");
  show(h("div", { class: "row" }, start, auto, src.apply_limit ? h("span", { class: "muted" }, `${l.source} allows ${src.apply_limit} open applications`) : null));
  return box;
}

function limitWarning(lim) {
  if (!lim || !lim.reached) return null;
  return h("div", { class: "warn" },
    h("p", {}, `${lim.source} allows ${lim.max} open applications and you have ${lim.open.length} recorded. Free one first (${lim.keep_hint}): `,
      h("a", { href: "#/applications" }, "Applications"), " or ", extLink(lim.manage_url, lim.manage_url)));
}

// withdraw: find the request on the site, show the site's own text, and
// remove it only after the user confirms.
async function withdraw(l, btn, box, done, force = false) {
  busy(btn, "Finding it on " + l.source + "…");
  try {
    const prep = await post(`applications/${encodeURIComponent(l.source)}/${encodeURIComponent(l.id)}/withdraw`, { force });
    const yes = confirm(`${prep.description}?\n\nThis removes it on ${l.source} and cannot be undone.`);
    busy(btn, yes ? "Removing…" : "Cancelling…");
    await post("withdrawals/" + encodeURIComponent(prep.token), { confirm: yes });
    idle(btn);
    if (yes) done();
  } catch (e) {
    idle(btn);
    if (/draw/.test(e.message) && !force && confirm(e.message + "\n\nRemove it anyway?")) return withdraw(l, btn, box, done, true);
    setError(box, e);
  }
}

async function renderApplications(gen) {
  app.replaceChildren(h("div", { class: "empty" }, "Loading…"));
  const data = await api("applications");
  if (stale(gen)) return;
  if (!data.available) {
    app.replaceChildren(h("div", { class: "empty" }, "Applications are not available in this server."));
    return;
  }
  const srcs = await api("sources");
  const can = Object.fromEntries(srcs.map((s) => [s.key, s]));
  const limits = data.limits.map((lim) => h("div", { class: "card" + (lim.open.length >= lim.max ? " warn" : "") },
    h("h3", {}, `${lim.source}: ${lim.open.length} of ${lim.max} open applications`),
    h("p", { class: "muted" }, "Keep: ", lim.keep_hint, ". Manage on the site: ", extLink(lim.manage_url, lim.manage_url)),
    h("p", { class: "muted" }, "Only applications recorded in funda are counted.")));
  const table = data.items.length === 0 ? h("div", { class: "empty" }, "No applications recorded yet. Use Apply in Chrome on a listing.")
    : h("table", { class: "list" },
      h("thead", {}, h("tr", {}, ["Applied", "Address", "City", "Price", "Source", ""].map((t) => h("th", {}, t)))),
      h("tbody", {}, data.items.map((a) => {
        const l = { source: a.source, id: a.listing_id };
        const cell = h("td", { class: "actions" });
        const forget = h("button", { onclick: async () => {
          if (!confirm("Forget this application in funda? It stays on the site.")) return;
          try { await post(`applications/${encodeURIComponent(a.source)}/${encodeURIComponent(a.listing_id)}`, undefined, "DELETE"); route(); } catch (e) { setError(cell, e); }
        } }, "Forget");
        const remove = can[a.source] && can[a.source].withdraw && h("button", { class: "danger", onclick: () => withdraw(l, remove, cell, route) }, "Remove on site…");
        cell.append(h("div", { class: "row" }, remove || "", forget));
        return h("tr", {},
          h("td", {}, fmtDate(a.applied_at)),
          h("td", { class: "addr" }, h("a", { href: detailHref(l) }, a.address || a.listing_id)),
          h("td", {}, a.city), h("td", {}, fmtPrice(a.price)), h("td", {}, a.source), cell);
      })));
  app.replaceChildren(h("div", {}, ...limits, h("div", { class: "card" }, h("h2", {}, "Applications"), table)));
}

window.addEventListener("hashchange", route);

// Theme button: Auto (system) -> Light -> Dark. theme.js applies the
// saved choice before the page draws.
const THEMES = ["auto", "light", "dark"];
const themeButton = document.getElementById("theme-toggle");
function showTheme() {
  const t = localStorage.getItem("funda-theme") || "auto";
  if (t === "auto") delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = t;
  if (themeButton) themeButton.textContent = { auto: "◐ Auto", light: "☀ Light", dark: "☾ Dark" }[t];
}
if (themeButton) {
  themeButton.addEventListener("click", () => {
    const t = localStorage.getItem("funda-theme") || "auto";
    localStorage.setItem("funda-theme", THEMES[(THEMES.indexOf(t) + 1) % THEMES.length]);
    showTheme();
  });
  showTheme();
}

// Installable app (PWA): register the service worker. Browsers allow it on
// localhost and HTTPS only; elsewhere this does nothing.
if ("serviceWorker" in navigator && (location.protocol === "https:" || ["localhost", "127.0.0.1", "[::1]"].includes(location.hostname))) {
  navigator.serviceWorker.register("/service-worker.js").catch(() => {});
}
route();
