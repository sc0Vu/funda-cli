// funda web UI: listings with filters, a map, and a listing detail page.
// Plain ES module, no build step. All text from listings goes through
// textContent (see h), never innerHTML, because it comes from scraped sites.

const app = document.getElementById("app");
const summary = document.getElementById("summary");

const FILTERS = ["source", "category", "city", "postcode", "min_price", "max_price", "min_area", "min_bedrooms", "details", "limit", "offset", "view"];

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

async function route() {
  clearMap();
  const { path, params } = parseHash();
  const m = path.match(/^\/listing\/([^/]+)\/(.+)$/);
  try {
    if (m) await renderDetail(decodeURIComponent(m[1]), decodeURIComponent(m[2]));
    else await renderList(params);
  } catch (err) {
    app.replaceChildren(h("div", { class: "error" }, err.message));
  }
}

async function renderList(params) {
  if (!sourcesCache) [sourcesCache, citiesCache] = await Promise.all([api("sources"), api("cities")]);
  const total = citiesCache.reduce((n, c) => n + c.listings, 0);
  summary.textContent = total + " listings in " + citiesCache.length + " cities";

  const view = params.get("view") || "table";
  const query = new URLSearchParams();
  for (const k of FILTERS) if (k !== "view" && params.get(k)) query.set(k, params.get(k));
  const results = h("section", { class: "results" }, h("div", { class: "empty" }, "Loading…"));
  app.replaceChildren(h("div", { class: "layout" }, filterForm(params), results));

  const page = await api("listings?" + query);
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
    h("label", {}, "Per page", select("limit", [["", "50"], ["100", "100"], ["250", "250"], ["500", "500"]])),
    h("button", { class: "primary", type: "submit" }, "Search"),
    h("button", { type: "button", onclick: () => setListHash(new URLSearchParams()) }, "Reset"));
  return form;
}

function listTable(items) {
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
    h("td", {}, l.has_details ? statusBadge(l.status) || "" : h("span", { class: "badge" }, "not fetched"))));
  return h("table", {},
    h("thead", {}, h("tr", {}, ["Source", "Address", "City", "Postcode", "Type"].map((t) => h("th", {}, t)),
      ["Price", "Area", "Bed"].map((t) => h("th", { class: "num" }, t)), h("th", {}, "Energy"), h("th", {}, "Status"))),
    h("tbody", {}, rows));
}

async function renderDetail(source, id) {
  app.replaceChildren(h("div", { class: "empty" }, "Loading…"));
  const l = await api("listings/" + encodeURIComponent(source) + "/" + encodeURIComponent(id));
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
        extLink(l.url, "Open on " + l.source + " ↗"),
        extLink(l.contact_url, "Contact form ↗")),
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

window.addEventListener("hashchange", route);
route();
