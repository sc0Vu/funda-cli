// funda-cli watch editor: build and edit monitor.yaml in the browser.
// Nothing is sent anywhere; the draft is kept in localStorage. The rules
// mirror monitor.Load in internal/monitor/config.go; postcodes and YAML
// import use the CLI's own Go code through funda.wasm when it loads.
(() => {
  'use strict';

  // SOURCES-BEGIN: checked against the CLI's source registry by
  // internal/sources/site_test.go. Keep it valid JSON.
  const SOURCES = {
    "canvas": { "categories": ["rent"], "auto_apply": false },
    "funda": { "categories": ["rent", "buy", "newbuild"], "auto_apply": false },
    "housinganywhere": { "categories": ["rent"], "auto_apply": false },
    "kamernet": { "categories": ["rent"], "auto_apply": false },
    "mvgm": { "categories": ["rent"], "auto_apply": true },
    "ourdomain": { "categories": ["rent"], "auto_apply": true },
    "vesteda": { "categories": ["rent"], "auto_apply": false }
  };
  // SOURCES-END

  const SOURCE_HINTS = {
    funda: 'funda.nl. Buy, rent and new-build.',
    mvgm: 'MVGM (ikwilhuren.nu). Automatic applications possible: read MVGM.md first.',
    kamernet: 'Kamernet rooms and flats.',
    housinganywhere: 'HousingAnywhere.',
    vesteda: 'Vesteda. Pages have no postcode: filter by city only.',
    canvas: 'Canvas (Greystar). Bullewijk and Diemen buildings are filed under amsterdam.',
    ourdomain: 'OurDomain. Amsterdam buildings are under amsterdam. Automatic signup needs apply residence and auto consent.',
  };
  const STORE_KEY = 'funda-watch-editor-v1';
  const DURATION = /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/;
  const $ = (id) => document.getElementById(id);

  const empty = () => ({
    settings: { interval: '10m', refresh_after: '30m', enrich_limit: 50, notify_existing: false },
    providers: [],
    watches: [],
    apply: null,
    agent: null,
    extra: {}, // top-level fields the editor does not edit (status_refresh, ...), kept as they are
  });

  const example = () => ({
    ...empty(),
    providers: [{ name: 'telegram_personal', type: 'telegram', token_env: 'TELEGRAM_BOT_TOKEN', chat_id_env: 'TELEGRAM_CHAT_ID' }],
    watches: [
      { name: 'utrecht-rent', source: 'funda', cities: 'utrecht', category: 'rent', max_price: 1800, min_area: 40, min_bedrooms: '', postcodes: '3513, 3514, 3521-3523', notify: ['telegram_personal'], auto_apply: false },
      { name: 'utrecht-rent-mvgm', source: 'mvgm', cities: 'utrecht', category: 'rent', max_price: 1600, min_area: '', min_bedrooms: '', postcodes: '', notify: ['telegram_personal'], auto_apply: false },
    ],
  });

  let state = load();
  let wasmReady = false;

  // ---------- persistence ----------
  function load() {
    try {
      const s = JSON.parse(localStorage.getItem(STORE_KEY));
      if (s && Array.isArray(s.watches)) return { ...empty(), ...s };
    } catch (e) { /* ignore a broken draft */ }
    return example();
  }
  function save() {
    try { localStorage.setItem(STORE_KEY, JSON.stringify(state)); } catch (e) { /* private mode */ }
  }

  // ---------- small DOM helper ----------
  function h(tag, attrs, ...kids) {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) {
      if (v === undefined || v === null || v === false) continue;
      if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
      else if (k === 'value') el.value = v;
      else if (k === 'checked') el.checked = !!v;
      else el.setAttribute(k, v === true ? '' : v);
    }
    for (const kid of kids.flat()) if (kid !== null && kid !== undefined && kid !== false) el.append(kid);
    return el;
  }
  function field(label, input, hint, wide) {
    return h('label', { class: 'we-field' + (wide ? ' wide' : '') }, label, input, hint ? h('small', {}, hint) : null);
  }
  // text/number input bound to obj[key]
  function bound(obj, key, opts = {}) {
    const type = opts.type || 'text';
    const el = h('input', { type, value: obj[key] ?? '', placeholder: opts.placeholder, min: type === 'number' ? 0 : undefined, step: opts.step });
    el.addEventListener('input', () => {
      obj[key] = type === 'number' ? (el.value === '' ? '' : Number(el.value)) : el.value;
      if (opts.rerender) render(); else update();
    });
    return el;
  }
  function checkbox(obj, key, label, rerender) {
    const el = h('input', { type: 'checkbox', checked: !!obj[key] });
    el.addEventListener('change', () => { obj[key] = el.checked; rerender ? render() : update(); });
    return h('label', { class: 'we-field we-check' }, el, label);
  }
  function select(obj, key, options, rerender) {
    const el = h('select', {}, options.map(([v, label]) => h('option', { value: v }, label)));
    el.value = obj[key] ?? options[0][0];
    el.addEventListener('change', () => { obj[key] = el.value; rerender ? render() : update(); });
    return el;
  }

  // ---------- rendering ----------
  function render() {
    renderWatches();
    renderProviders();
    renderSettings();
    renderApply();
    renderAgent();
    update();
  }

  function renderWatches() {
    const box = $('we-watches');
    box.replaceChildren();
    if (!state.watches.length) box.append(h('div', { class: 'we-empty' }, 'No watches yet. Add one to start.'));
    state.watches.forEach((w, i) => {
      const src = SOURCES[w.source] || SOURCES.funda;
      const cats = src.categories.map((c) => [c, { rent: 'Rent', buy: 'Buy', newbuild: 'New-build' }[c]]);
      if (!src.categories.includes(w.category)) w.category = src.categories[0];
      if (!src.auto_apply) w.auto_apply = false;
      const notify = h('div', { class: 'we-chips' },
        state.providers.length ? state.providers.map((p) => {
          const el = h('input', { type: 'checkbox', checked: (w.notify || []).includes(p.name) });
          el.addEventListener('change', () => {
            const set = new Set(w.notify || []);
            el.checked ? set.add(p.name) : set.delete(p.name);
            w.notify = state.providers.map((q) => q.name).filter((n) => set.has(n));
            update();
          });
          return h('label', {}, el, p.name || '(unnamed)');
        }) : h('span', { class: 'we-hint' }, 'Add a provider below to get alerts.'));
      box.append(h('div', { class: 'we-item' },
        h('div', { class: 'we-item-head' }, h('strong', {}, w.name || 'New watch'),
          h('button', { class: 'we-remove', type: 'button', onclick: () => { state.watches.splice(i, 1); render(); } }, 'Remove')),
        h('div', { class: 'we-grid' },
          field('Name', bound(w, 'name', { placeholder: 'utrecht-rent', rerender: false }), 'Unique; used in alerts.'),
          field('Source', select(w, 'source', Object.keys(SOURCES).map((k) => [k, k]), true)),
          field('Category', select(w, 'category', cats)),
          field('Cities', bound(w, 'cities', { placeholder: 'utrecht, amersfoort' }), 'Comma separated, as the site names them.', true),
          field('Max price (€)', bound(w, 'max_price', { type: 'number', placeholder: 'any' })),
          field('Min area (m²)', bound(w, 'min_area', { type: 'number', placeholder: 'any' })),
          field('Min bedrooms', bound(w, 'min_bedrooms', { type: 'number', placeholder: 'any' })),
          field('Max flood depth (m)', bound(w, 'max_flood_depth', { type: 'number', placeholder: 'any', step: 0.1 }), 'Skip listings that could flood deeper if the dikes fail. 0 means dry only.'),
          h('div', { class: 'we-field' }, checkbox(w, 'show_flood', 'Show flood depth in alerts'),
            h('small', {}, 'From Rijkswaterstaat flood maps; on whenever a max flood depth is set.')),
          field('Min safety (1–9)', bound(w, 'min_safety', { type: 'number', placeholder: 'any', min: 1, max: 9, step: 1 }), 'Skip listings whose Leefbaarometer safety class is lower. 5 is about the Dutch average.'),
          h('div', { class: 'we-field' }, checkbox(w, 'show_area', 'Show neighbourhood in alerts'),
            h('small', {}, 'Safety, livability, crime and neighbourhood figures; on whenever a min safety is set.')),
          field('Postcodes', bound(w, 'postcodes', { placeholder: '3511, 3512AB, 1181-1189' }), 'Optional: areas, prefixes or LO-HI ranges, comma separated. Empty means the whole city.', true),
          field('Notify', notify, null, true),
          src.auto_apply ? h('div', { class: 'we-field wide' }, checkbox(w, 'auto_apply', 'Apply automatically to new matches'),
            h('small', {}, 'Sends an application without you clicking through the form, from Chrome where you are logged in to the site.')) : null,
          h('p', { class: 'we-hint we-field wide' }, SOURCE_HINTS[w.source] || ''))));
      // keep the title in step with the name without re-rendering the form
      box.lastChild.querySelector('input').addEventListener('input', (e) => {
        box.children[i].querySelector('.we-item-head strong').textContent = e.target.value || 'New watch';
      });
    });
  }

  function renderProviders() {
    const box = $('we-providers');
    box.replaceChildren();
    if (!state.providers.length) box.append(h('div', { class: 'we-empty' }, 'No providers. Without one, matches only show in funda serve and funda check.'));
    state.providers.forEach((p, i) => {
      const fields = {
        telegram: [field('Bot token variable', bound(p, 'token_env', { placeholder: 'TELEGRAM_BOT_TOKEN' })),
          field('Chat ID variable', bound(p, 'chat_id_env', { placeholder: 'TELEGRAM_CHAT_ID' }))],
        webhook: [field('URL variable', bound(p, 'url_env', { placeholder: 'ALERT_WEBHOOK_URL' }), 'The variable holds an HTTPS URL.')],
        smtp: [field('Host', bound(p, 'host', { placeholder: 'smtp.gmail.com' })),
          field('Port', select(p, 'port', [['587', '587 (STARTTLS)'], ['465', '465 (TLS)']])),
          field('Username variable', bound(p, 'username_env', { placeholder: 'SMTP_USERNAME' })),
          field('Password variable', bound(p, 'password_env', { placeholder: 'SMTP_PASSWORD' })),
          field('From', bound(p, 'from', { placeholder: 'you@example.org' })),
          field('To', bound(p, 'to', { placeholder: 'you@example.org, partner@example.org' }), 'Comma separated.', true)],
      }[p.type] || [];
      const name = bound(p, 'name', { placeholder: 'telegram_personal' });
      // Watches refer to providers by name: carry a rename over to them.
      let before = p.name;
      name.addEventListener('focus', () => { before = p.name; });
      name.addEventListener('change', () => {
        state.watches.forEach((w) => { w.notify = (w.notify || []).map((n) => (n === before ? p.name : n)); });
        before = p.name;
        render();
      });
      box.append(h('div', { class: 'we-item' },
        h('div', { class: 'we-item-head' }, h('strong', {}, { telegram: 'Telegram', webhook: 'Webhook', smtp: 'Email (SMTP)' }[p.type] || p.type),
          h('button', { class: 'we-remove', type: 'button', onclick: () => {
            state.watches.forEach((w) => { w.notify = (w.notify || []).filter((n) => n !== p.name); });
            state.providers.splice(i, 1); render();
          } }, 'Remove')),
        h('div', { class: 'we-grid' }, field('Name', name, 'Watches refer to it.'), fields)));
    });
  }

  function renderSettings() {
    const s = state.settings;
    $('we-settings').replaceChildren(
      field('Check interval', bound(s, 'interval', { placeholder: '10m' }), 'Go duration: 10m, 1h.'),
      field('Refresh details after', bound(s, 'refresh_after', { placeholder: '30m' })),
      field('Details per city per check', bound(s, 'enrich_limit', { type: 'number', placeholder: '50' })),
      h('div', { class: 'we-field wide' }, checkbox(s, 'notify_existing', 'Alert on listings that already match when a watch is new'),
        h('small', {}, 'Off: a new watch first records what exists, and alerts start with the next new listing.')));
  }

  function renderApply() {
    const box = $('we-apply');
    if (!state.apply) {
      box.replaceChildren(h('button', { class: 'btn btn-secondary we-small', type: 'button', onclick: () => {
        state.apply = { name: '', email: '', phone: '', message: 'Dear landlord,\n\nI would like to view {address} in {city}.\n\nKind regards,\n{name}', residence: '', auto_consent: false };
        render();
      } }, 'Add apply details'));
      return;
    }
    const a = state.apply;
    box.replaceChildren(h('div', { class: 'we-grid' },
      field('Full name', bound(a, 'name', { placeholder: 'Sam de Vries' })),
      field('Email', bound(a, 'email', { type: 'email', placeholder: 'sam@example.org' })),
      field('Phone', bound(a, 'phone', { placeholder: '0612345678' })),
      field('First name', bound(a, 'first_name', { placeholder: 'optional' }), 'For forms with separate name fields.'),
      field('Last name', bound(a, 'last_name', { placeholder: 'optional' })),
      field('Residence', select(a, 'residence', [['', 'Not set'], ['nl', 'Netherlands (nl)'], ['eu', 'EU (eu)'], ['non_eu', 'Outside the EU (non_eu)']]), 'Only for automatic signups (OurDomain).'),
      field('Message', (() => { const t = h('textarea', { value: a.message || '' }); t.addEventListener('input', () => { a.message = t.value; update(); }); return t; })(),
        'Placeholders: {name}, {email}, {phone}, {address}, {postcode}, {city}, {price}, {url}.', true),
      h('div', { class: 'we-field wide' }, checkbox(a, 'auto_consent', 'Let automatic applications accept privacy and terms switches for me'),
        h('small', {}, 'OurDomain/Presendoo: the privacy consent includes an EDR credit check.')),
      h('div', { class: 'we-field wide' }, h('button', { class: 'we-remove', type: 'button', onclick: () => { state.apply = null; render(); } }, 'Remove apply details'))));
  }

  function renderAgent() {
    const box = $('we-agent');
    if (!state.agent) {
      box.replaceChildren(h('button', { class: 'btn btn-secondary we-small', type: 'button', onclick: () => { state.agent = { token_env: 'FUNDA_AGENT_TOKEN' }; render(); } }, 'Use an agent'));
      return;
    }
    box.replaceChildren(h('div', { class: 'we-grid' },
      field('Token variable', bound(state.agent, 'token_env', { placeholder: 'FUNDA_AGENT_TOKEN' }), 'Server and agent read the same long random token from it.'),
      h('div', { class: 'we-field' }, h('button', { class: 'we-remove', type: 'button', onclick: () => { state.agent = null; render(); } }, 'Remove agent'))));
  }

  // ---------- config model ----------
  const list = (s) => String(s ?? '').split(',').map((x) => x.trim()).filter(Boolean);
  const num = (v) => (v === '' || v === null || v === undefined ? undefined : Number(v));

  // toConfig builds the object written to the file, in the CLI's field order.
  function toConfig() {
    const s = state.settings;
    const c = {
      interval: s.interval || '10m',
      refresh_after: s.refresh_after || '30m',
      enrich_limit: num(s.enrich_limit) || 50,
      notify_existing: !!s.notify_existing,
      ...state.extra,
    };
    if (state.providers.length) {
      c.providers = {};
      for (const p of state.providers) {
        const o = { type: p.type };
        if (p.type === 'telegram') Object.assign(o, { token_env: p.token_env, chat_id_env: p.chat_id_env });
        if (p.type === 'webhook') Object.assign(o, { url_env: p.url_env });
        if (p.type === 'smtp') Object.assign(o, { host: p.host, port: Number(p.port || 587), username_env: p.username_env, password_env: p.password_env, from: p.from, to: list(p.to) });
        c.providers[p.name] = clean(o);
      }
    }
    c.watches = state.watches.map((w) => {
      const cities = list(w.cities).map((x) => x.toLowerCase());
      const o = { name: w.name, source: w.source };
      if (cities.length === 1) o.city = cities[0]; else o.cities = cities;
      Object.assign(o, { category: w.category, max_price: num(w.max_price), min_area: num(w.min_area), min_bedrooms: num(w.min_bedrooms) });
      const pcs = list(w.postcodes);
      if (pcs.length) o.postcodes = pcs;
      o.notify = w.notify && w.notify.length ? w.notify : undefined;
      if (w.auto_apply && (SOURCES[w.source] || {}).auto_apply) o.auto_apply = true;
      o.max_flood_depth = num(w.max_flood_depth);
      if (w.show_flood) o.show_flood = true;
      o.min_safety = num(w.min_safety);
      if (w.show_area) o.show_area = true;
      return clean(o);
    });
    if (state.agent) c.agent = { token_env: state.agent.token_env };
    if (state.apply) {
      const a = state.apply;
      c.apply = clean({ name: a.name, first_name: a.first_name, last_name: a.last_name, email: a.email, phone: a.phone,
        residence: a.residence || undefined, auto_consent: a.auto_consent || undefined, message: a.message });
    }
    return c;
  }
  function clean(o) {
    for (const k of Object.keys(o)) if (o[k] === undefined || o[k] === '' || Number.isNaN(o[k])) delete o[k];
    return o;
  }

  // fromConfig loads a parsed config (JSON object) into the editor state.
  function fromConfig(c) {
    if (!c || typeof c !== 'object' || Array.isArray(c)) throw new Error('not a monitor config');
    const s = empty();
    const known = new Set(['interval', 'refresh_after', 'enrich_limit', 'notify_existing', 'providers', 'watches', 'apply', 'agent']);
    for (const [k, v] of Object.entries(c)) if (!known.has(k)) s.extra[k] = v;
    for (const k of ['interval', 'refresh_after', 'enrich_limit', 'notify_existing']) if (c[k] !== undefined) s.settings[k] = c[k];
    s.providers = Object.entries(c.providers || {}).map(([name, p]) => ({ name, ...p, port: p.port ? String(p.port) : undefined, to: (p.to || []).join(', ') }));
    s.watches = (c.watches || []).map((w) => ({
      name: w.name || '', source: w.source || 'funda', category: w.category || 'rent',
      cities: [w.city, ...(w.cities || [])].filter(Boolean).join(', '),
      max_price: w.max_price ?? '', min_area: w.min_area ?? '', min_bedrooms: w.min_bedrooms ?? '',
      postcodes: [].concat(w.postcodes || []).join(', '), notify: w.notify || [], auto_apply: !!w.auto_apply,
      max_flood_depth: w.max_flood_depth ?? '', show_flood: !!w.show_flood,
      min_safety: w.min_safety ?? '', show_area: !!w.show_area,
    }));
    s.apply = c.apply ? { ...c.apply } : null;
    s.agent = c.agent ? { token_env: c.agent.token_env || '' } : null;
    return s;
  }

  // ---------- validation (mirrors monitor.Load) ----------
  function problems(c) {
    const out = [];
    const err = (m) => out.push(['error', m]);
    const warn = (m) => out.push(['warn', m]);
    for (const k of ['interval', 'refresh_after']) if (!DURATION.test(String(c[k])) || parseFloat(c[k]) <= 0) err(`${k}: "${c[k]}" is not a positive duration such as 10m or 1h`);
    const names = new Set();
    for (const p of state.providers) {
      if (!p.name || names.has(p.name)) err('provider names must be nonempty and unique');
      names.add(p.name);
      if (/\s/.test(p.name || '')) err(`provider ${p.name}: no spaces in names`);
      if (p.type === 'telegram' && (!p.token_env || !p.chat_id_env)) warn(`provider ${p.name}: set both variable names`);
      if (p.type === 'webhook' && !p.url_env) warn(`provider ${p.name}: set the URL variable name`);
      if (p.type === 'smtp' && (!p.host || !p.from || !list(p.to).length)) err(`provider ${p.name}: SMTP requires host, port (465 or 587), from and to`);
    }
    const watchNames = new Set();
    if (!c.watches.length) warn('no watches yet');
    c.watches.forEach((w, i) => {
      const label = `watch ${w.name || '#' + (i + 1)}`;
      if (!w.name || watchNames.has(w.name)) err('watch names must be nonempty and unique');
      watchNames.add(w.name);
      if (!w.city && !(w.cities || []).length) err(`${label}: city or cities is required`);
      const src = SOURCES[w.source];
      if (!src) err(`${label}: unknown source ${w.source}`);
      else if (!src.categories.includes(w.category)) err(`${label}: ${w.source} supports ${src.categories.join(', ')} only`);
      for (const k of ['max_price', 'min_area', 'min_bedrooms']) if (w[k] < 0) err(`${label}: negative filters`);
      if (w.max_flood_depth < 0) err(`${label}: max_flood_depth must be 0 or more meters`);
      if (w.min_safety != null && (w.min_safety < 1 || w.min_safety > 9 || !Number.isInteger(w.min_safety))) err(`${label}: min_safety must be 1 to 9`);
      if (w.postcodes) {
        const res = checkPostcodes(w.postcodes.join(','));
        if (res.error) err(`${label}: ${res.error}`);
      }
      for (const n of w.notify || []) if (!names.has(n)) err(`${label}: unknown provider ${n}`);
      if (!(w.notify || []).length) warn(`${label}: no provider, so no alerts`);
      if (w.auto_apply && w.source === 'ourdomain' && (!c.apply || !c.apply.residence || !c.apply.auto_consent)) warn(`${label}: OurDomain automatic signup needs apply details with residence and auto consent; otherwise every match is skipped`);
      if (w.auto_apply && w.source !== 'ourdomain' && !c.apply) warn(`${label}: automatic applications use your apply details; add them`);
    });
    if (c.apply) {
      if (!String(c.apply.name || '').trim()) err('apply: name is required');
      if (!String(c.apply.email || '').includes('@')) err('apply: a valid email is required');
      if (!String(c.apply.message || '').trim()) err('apply: message is required');
    }
    if (c.agent && !String(c.agent.token_env || '').trim()) err('agent: token_env is required');
    return out;
  }

  // checkPostcodes uses the CLI's parser in funda.wasm, or a close
  // approximation until it has loaded.
  function checkPostcodes(text) {
    if (wasmReady && globalThis.fundaPostcodes) {
      try { const r = JSON.parse(globalThis.fundaPostcodes(text)); return { error: r.error }; } catch (e) { /* fall through */ }
    }
    for (const p of list(text)) {
      const one = (x) => /^\d{4}\s?([A-Za-z]{2})?$/.test(x) || /^\d{1,3}$/.test(x);
      const [lo, hi, more] = p.split('-');
      if (more !== undefined || !one(lo.trim()) || (hi !== undefined && !one(hi.trim()))) return { error: `invalid postcode ${JSON.stringify(p)}` };
    }
    return {};
  }

  // ---------- YAML output ----------
  const RESERVED = /^(true|false|yes|no|on|off|null|y|n|~)$/i;
  function scalar(v) {
    if (typeof v === 'number' || typeof v === 'boolean') return String(v);
    if (v === null || v === undefined) return 'null';
    const s = String(v);
    if (s !== '' && /^[A-Za-z_][A-Za-z0-9_.\/@+ -]*$/.test(s) && !RESERVED.test(s) && !/\s$/.test(s) && !/ #|: /.test(s)) return s;
    return JSON.stringify(s);
  }
  function yaml(v, indent = '') {
    if (Array.isArray(v)) {
      if (v.every((x) => typeof x !== 'object' || x === null)) return '[' + v.map(scalar).join(', ') + ']';
      return v.map((item) => {
        const body = yaml(item, indent + '  ');
        return '\n' + indent + '- ' + body.replace(/^\n\s*/, '');
      }).join('');
    }
    if (v && typeof v === 'object') {
      return Object.entries(v).map(([k, val]) => {
        const key = '\n' + indent + scalar(k) + ':';
        if (typeof val === 'string' && val.includes('\n')) {
          return key + ' |\n' + val.replace(/\s+$/, '').split('\n').map((l) => (l ? indent + '  ' + l : '')).join('\n');
        }
        if (val && typeof val === 'object' && !(Array.isArray(val) && val.every((x) => typeof x !== 'object' || x === null))) {
          if (Array.isArray(val) && !val.length) return key + ' []';
          if (!Array.isArray(val) && !Object.keys(val).length) return key + ' {}';
          return key + yaml(val, indent + '  ');
        }
        return key + ' ' + yaml(val, indent);
      }).join('');
    }
    return scalar(v);
  }
  function toYAML(c) {
    return '# funda-cli monitor config, made with the watch editor.\n# Check it with: funda watch list --config monitor.yaml\n' + yaml(c).replace(/^\n/, '') + '\n';
  }

  // ---------- output panel ----------
  function update() {
    save();
    const c = toConfig();
    $('we-yaml').textContent = toYAML(c);
    const ps = problems(c);
    $('we-problems').replaceChildren(...(ps.length ? ps : [['ok', 'Looks valid. funda checks it again when it loads the file.']])
      .map(([kind, msg]) => h('li', { class: kind }, msg)));
  }

  function download(name, text, type) {
    const url = URL.createObjectURL(new Blob([text], { type }));
    const a = h('a', { href: url, download: name });
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
  function status(msg, bad) {
    const el = $('we-status');
    el.textContent = msg;
    el.className = 'we-status' + (bad ? ' bad' : '');
  }
  function confirmErrors() {
    const errors = problems(toConfig()).filter(([k]) => k === 'error');
    return !errors.length || confirm(`The config has ${errors.length} problem(s); funda will refuse to load it:\n\n${errors.map((e) => e[1]).join('\n')}\n\nDownload anyway?`);
  }

  // parseText reads JSON, or YAML through funda.wasm.
  async function parseText(text) {
    try { return JSON.parse(text); } catch (e) { /* not JSON */ }
    await loadWasm();
    if (!globalThis.fundaConfigToJSON) throw new Error('YAML import needs funda.wasm, which did not load; paste JSON instead');
    const r = JSON.parse(globalThis.fundaConfigToJSON(text));
    if (r.error) throw new Error(r.error);
    return r.value;
  }

  let wasmLoading = null;
  function loadWasm() {
    if (wasmReady) return Promise.resolve();
    if (wasmLoading) return wasmLoading;
    wasmLoading = (async () => {
      if (typeof Go === 'undefined') return;
      const go = new Go();
      const res = await WebAssembly.instantiateStreaming(fetch('./funda.wasm'), go.importObject);
      go.run(res.instance);
      for (let i = 0; i < 50 && !globalThis.fundaReady; i++) await new Promise((r) => setTimeout(r, 20));
      wasmReady = !!globalThis.fundaPostcodes;
      if (wasmReady) update();
    })().catch(() => { /* keep the approximation */ });
    return wasmLoading;
  }

  // ---------- wiring ----------
  $('we-add-watch').addEventListener('click', () => {
    state.watches.push({ name: '', source: 'funda', cities: '', category: 'rent', max_price: '', min_area: '', min_bedrooms: '', postcodes: '',
      notify: state.providers.map((p) => p.name).slice(0, 1), auto_apply: false });
    render();
    const items = $('we-watches').querySelectorAll('.we-item');
    items[items.length - 1].querySelector('input').focus();
  });
  $('we-add-provider').addEventListener('click', () => {
    const type = $('we-provider-type').value;
    const base = { telegram: 'telegram_personal', smtp: 'email', webhook: 'webhook' }[type];
    let name = base;
    for (let n = 2; state.providers.some((p) => p.name === name); n++) name = base + '_' + n;
    const p = { name, type };
    if (type === 'telegram') Object.assign(p, { token_env: 'TELEGRAM_BOT_TOKEN', chat_id_env: 'TELEGRAM_CHAT_ID' });
    if (type === 'smtp') Object.assign(p, { port: '587', username_env: 'SMTP_USERNAME', password_env: 'SMTP_PASSWORD' });
    if (type === 'webhook') p.url_env = 'ALERT_WEBHOOK_URL';
    state.providers.push(p);
    render();
  });
  $('we-example').addEventListener('click', () => {
    if (state.watches.length && !confirm('Replace your draft with the example?')) return;
    state = example(); render(); status('Loaded the example.');
  });
  $('we-reset').addEventListener('click', () => {
    if (!confirm('Clear the draft and start empty?')) return;
    state = empty(); render(); status('Started empty.');
  });
  $('we-open').addEventListener('change', async (e) => {
    const file = e.target.files[0];
    e.target.value = '';
    if (!file) return;
    try {
      state = fromConfig(await parseText(await file.text()));
      render();
      status(`Opened ${file.name}: ${state.watches.length} watch(es).`);
    } catch (err) {
      status(`Could not open ${file.name}: ${err.message}`, true);
    }
  });
  $('we-download').addEventListener('click', () => { if (confirmErrors()) download('monitor.yaml', toYAML(toConfig()), 'application/yaml'); });
  $('we-download-json').addEventListener('click', () => { if (confirmErrors()) download('monitor.json', JSON.stringify(toConfig(), null, 2) + '\n', 'application/json'); });
  $('we-copy').addEventListener('click', async () => {
    try { await navigator.clipboard.writeText(toYAML(toConfig())); status('Copied monitor.yaml.'); } catch (e) { status('Copy failed: select the text instead.', true); }
  });

  // Exposed for the site's own tests.
  globalThis.fundaWatchEditor = { toConfig, toYAML, fromConfig, problems, setState: (s) => { state = s; render(); } };

  render();
  loadWasm();
})();
