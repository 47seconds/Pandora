(() => {
  'use strict';
  const app = document.getElementById('app');
  const state = { user: null, timer: null, rid: 0, reviewCount: null };
  // The server stamps this script's URL with a content version (?v=...); reuse it for images
  // so a CDN never serves art from an older release.
  const ver = document.currentScript ? new URL(document.currentScript.src, location.href).search : '';
  const asset = (name) => name + ver;

  // PR titles, descriptions, names and AI text are untrusted: escape everything dynamic.
  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const $ = (id) => document.getElementById(id);

  // ---------- icons (lucide paths, inline SVG; no inline styles, so the CSP stays strict) ----------
  const ICONS = {
    pr: '<circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M13 6h3a2 2 0 0 1 2 2v7"/><path d="M6 9v12"/>',
    eye: '<path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/>',
    grid: '<rect width="7" height="9" x="3" y="3" rx="1"/><rect width="7" height="5" x="14" y="3" rx="1"/><rect width="7" height="9" x="14" y="12" rx="1"/><rect width="7" height="5" x="3" y="16" rx="1"/>',
    list: '<path d="M8 6h13"/><path d="M8 12h13"/><path d="M8 18h13"/><path d="M3 6h.01"/><path d="M3 12h.01"/><path d="M3 18h.01"/>',
    users: '<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>',
    sliders: '<path d="M21 4h-7"/><path d="M10 4H3"/><path d="M21 12h-9"/><path d="M8 12H3"/><path d="M21 20h-5"/><path d="M12 20H3"/><path d="M14 2v4"/><path d="M8 10v4"/><path d="M16 18v4"/>',
    logout: '<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><path d="m16 17 5-5-5-5"/><path d="M21 12H9"/>',
    ext: '<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>',
    back: '<path d="m12 19-7-7 7-7"/><path d="M19 12H5"/>',
    menu: '<path d="M4 6h16"/><path d="M4 12h16"/><path d="M4 18h16"/>',
    search: '<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/>',
    sync: '<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/>',
    alert: '<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3"/><path d="M12 9v4"/><path d="M12 17h.01"/>',
    shield: '<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/>',
    merge: '<circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M6 21V9a9 9 0 0 0 9 9"/>',
    check: '<path d="M20 6 9 17l-5-5"/>',
    x: '<path d="M18 6 6 18"/><path d="m6 6 12 12"/>',
    inbox: '<path d="M22 12h-6l-2 3h-4l-2-3H2"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/>',
    commit: '<circle cx="12" cy="12" r="3"/><path d="M3 12h6"/><path d="M15 12h6"/>',
    github: '<path d="M15 22v-4a4.8 4.8 0 0 0-1-3.5c3 0 6-2 6-5.5.08-1.25-.27-2.48-1-3.5.28-1.15.28-2.35 0-3.5 0 0-1 0-3 1.5-2.64-.5-5.36-.5-8 0C6 2 5 2 5 2c-.3 1.15-.3 2.35 0 3.5A5.403 5.403 0 0 0 4 9c0 3.5 3 5.5 6 5.5-.39.49-.68 1.05-.85 1.65-.17.6-.22 1.23-.15 1.85v4"/><path d="M9 18c-4.51 2-5-2-7-2"/>',
  };
  const icon = (name, cls = '') => `<svg class="i ${cls}" viewBox="0 0 24 24" aria-hidden="true">${ICONS[name]}</svg>`;

  const STATUS = {
    queued: ['Queued', 'blue'], ai_review: ['Reviewing', 'blue'], ai_passed: ['AI passed', 'green'],
    needs_human: ['Needs human', 'amber'], blocked: ['Blocked', 'red'], error: ['Error', 'red'],
    superseded: ['Superseded', 'grey'], rejected: ['Rejected', 'red'], merged: ['Merged', 'purple'], closed: ['Closed', 'grey'],
    draft: ['Draft', 'grey'], none: ['Not reviewed', 'grey'],
    testing: ['Testing', 'blue'], tests_passed: ['Tests passed', 'green'], tests_failed: ['Tests failed', 'red'],
    test_error: ['Test error', 'amber'], approved: ['Approved', 'purple'],
  };
  const LIVE = ['queued', 'ai_review', 'testing'];
  const badge = (k) => { const [l, c] = STATUS[k] || [k, 'grey']; return `<span class="badge b-${c}${LIVE.includes(k) ? ' live' : ''}">${esc(l)}</span>`; };
  const prStatus = (p) => p.latest_run && ['rejected', 'tests_failed'].includes(p.latest_run.status) ? badge(p.latest_run.status) : p.state === 'closed' ? badge(p.merged ? 'merged' : 'closed') : p.draft ? badge('draft') : badge(p.latest_run ? p.latest_run.status : 'none');
  const needsMe = (p) => p.latest_run && ['needs_human', 'tests_passed'].includes(p.latest_run.status);

  const short = (sha) => esc((sha || '').slice(0, 7));
  const when = (iso) => iso ? new Date(iso).toLocaleString() : '';
  const ago = (iso) => {
    if (!iso) return '';
    const s = Math.max(0, (Date.now() - new Date(iso)) / 1000);
    if (s < 60) return 'just now';
    if (s < 3600) return Math.floor(s / 60) + 'm ago';
    if (s < 86400) return Math.floor(s / 3600) + 'h ago';
    return Math.floor(s / 86400) + 'd ago';
  };
  const hours = (h) => !h ? '–' : h < 48 ? h.toFixed(1) + ' h' : (h / 24).toFixed(1) + ' d';
  const prUpdated = (p) => p.gh_updated_at || p.updated_at;
  const isAdmin = (r) => r === 'admin' || r === 'superadmin';
  const roleLabel = (r) => r === 'superadmin' ? 'super-admin' : r;
  const ROLE_TONE = { superadmin: 'purple', admin: 'blue', user: 'green', pending: 'amber' };

  // A stable category colour per repository, so the same repo always reads the same.
  const repoTone = (repo) => { let h = 0; for (const ch of String(repo)) h = (h * 31 + ch.charCodeAt(0)) >>> 0; return 'c' + (1 + (h % 6)); };
  const repoTag = (repo, number) => `<span class="repo ${repoTone(repo)}" title="${esc(repo)}">${esc(String(repo).split('/').pop())}${number ? '#' + number : ''}</span>`;
  const initials = (s) => esc(String(s || '?').replace(/^@/, '').slice(0, 2).toUpperCase());
  // GitHub serves an avatar for any login at avatars.githubusercontent.com/<login> (allowed by the CSP).
  const avatar = (login, url, cls = '') => {
    const src = url || (login ? 'https://avatars.githubusercontent.com/' + encodeURIComponent(login) + '?s=64' : '');
    return src ? `<img class="av ${cls}" src="${esc(src)}" alt="" loading="lazy">` : `<span class="av av-fallback ${cls}" aria-hidden="true">${initials(login)}</span>`;
  };
  // A broken avatar becomes an initials bubble (no inline onerror: the CSP forbids it).
  document.addEventListener('error', (e) => {
    const img = e.target;
    if (!(img instanceof HTMLImageElement) || !img.classList.contains('av')) return;
    const s = document.createElement('span');
    s.className = img.className + ' av-fallback';
    s.textContent = '?';
    img.replaceWith(s);
  }, true);

  const theme = {
    get() { try { return localStorage.getItem('pandora_theme') || 'system'; } catch { return 'system'; } },
    set(v) {
      try { v === 'system' ? localStorage.removeItem('pandora_theme') : localStorage.setItem('pandora_theme', v); } catch {}
      if (v === 'light' || v === 'dark') document.documentElement.setAttribute('data-theme', v);
      else document.documentElement.removeAttribute('data-theme');
    },
  };

  async function api(path, opts = {}) {
    const method = opts.method || 'GET';
    const headers = {};
    if (opts.body) headers['Content-Type'] = 'application/json';
    if (method !== 'GET') headers['X-Pandora-CSRF'] = '1'; // required by the server for writes
    const res = await fetch(path, { method, headers, body: opts.body, credentials: 'same-origin' });
    let body = null;
    try { body = await res.json(); } catch {}
    if (res.status === 401) { state.user = null; stopRefresh(); renderLogin(); throw new Error('signed out'); }
    if (!res.ok) { const err = new Error((body && body.error) || 'Request failed (' + res.status + ')'); err.body = body; throw err; }
    return body;
  }

  function stopRefresh() { if (state.timer) { clearInterval(state.timer); state.timer = null; } }
  function startRefresh(fn, ms = 30000) { stopRefresh(); state.timer = setInterval(() => { if (!document.hidden) fn(); }, ms); }

  // ---------- chrome: sidebar + main, as the DialFlow dashboard ----------
  function shell(active, inner) {
    const u = state.user, pending = u.role === 'pending', admin = isAdmin(u.role);
    const link = (h, key, ico, label, extra = '') =>
      `<li><a href="${h}" class="sb-link ${active === key ? 'active' : ''}" ${active === key ? 'aria-current="page"' : ''}>${icon(ico)}<span class="lbl">${label}</span>${extra}</a></li>`;
    const groups = [];
    if (!pending) groups.push(['Pull requests', link('#/my', 'my', 'pr', 'My pull requests') + link('#/reviews', 'reviews', 'eye', 'To review', '<span class="count" id="revcount"></span>')]);
    if (admin) groups.push(['Admin', link('#/admin', 'admin', 'grid', 'Overview') + link('#/admin/prs', 'admin-prs', 'list', 'All pull requests') + link('#/admin/users', 'admin-users', 'users', 'Users')]);
    groups.push(['Account', link('#/settings', 'settings', 'sliders', 'Settings')]);
    app.innerHTML = `
      <div class="frame" id="frame">
        <aside class="sidebar" id="sidebar">
          <div class="sb-head"><a class="brand" href="#/"><img src="${asset('icon-192.png')}" alt=""><span>Pandora<small>PR review &amp; release</small></span></a></div>
          <nav class="sb-nav" aria-label="Main">${groups.map(([l, items]) => `<div class="sb-group"><p class="sb-label">${l}</p><ul>${items}</ul></div>`).join('')}</nav>
          <div class="sb-foot"><div class="me">${avatar(u.github_login, u.avatar_url)}
            <div class="who"><strong>${esc(u.name || u.github_login)}</strong><span>@${esc(u.github_login)} · ${esc(roleLabel(u.role))}</span></div>
            <button class="ghost icon sm" id="logout" aria-label="Log out" title="Log out">${icon('logout')}</button></div></div>
        </aside>
        <div class="scrim" id="scrim"></div>
        <div>
          <div class="topbar"><button class="ghost icon" id="menubtn" aria-label="Open menu">${icon('menu')}</button>
            <a class="brand" href="#/"><img src="${asset('icon-192.png')}" alt="">Pandora</a></div>
          <main id="main"><div class="page" id="page">${inner}</div></main>
        </div>
      </div>`;
    $('logout').onclick = async () => { try { await api('/auth/logout', { method: 'POST' }); } catch {} state.user = null; stopRefresh(); renderLogin(); };
    const frame = $('frame');
    $('menubtn').onclick = () => frame.classList.add('nav-open');
    $('scrim').onclick = () => frame.classList.remove('nav-open');
    $('sidebar').addEventListener('click', (e) => { if (e.target.closest('a')) frame.classList.remove('nav-open'); });
    if (!pending) paintReviewCount();
  }

  // The "To review" badge: how many open PRs list you as a reviewer; highlighted when one waits on you.
  function paintReviewCount(prs) {
    if (prs) state.reviewCount = { n: prs.length, hot: prs.some(needsMe) };
    const el = $('revcount');
    if (el && state.reviewCount) { el.textContent = state.reviewCount.n || ''; el.classList.toggle('hot', state.reviewCount.hot); }
    if (!prs && !state.reviewCountFetching) {
      state.reviewCountFetching = true;
      api('/api/v1/me/reviews').then((r) => paintReviewCount(r)).catch(() => {}).finally(() => { state.reviewCountFetching = false; });
    }
  }

  const header = (title, sub = '', actions = '') =>
    `<div class="ph"><div class="t"><h1>${title}</h1>${sub ? `<p>${sub}</p>` : ''}</div>${actions ? `<div class="toolbar">${actions}</div>` : ''}</div>`;
  const skeleton = () => `<div class="card skel-card"><div class="skel h28"></div><div class="skel w80"></div><div class="skel w60"></div><div class="skel w40"></div></div>`;
  const emptyState = (title, text, ico = 'inbox') => `<div class="empty"><span class="ico">${icon(ico)}</span><strong>${title}</strong>${text ? `<span>${text}</span>` : ''}</div>`;

  function showError(e) {
    const m = $('page');
    if (m && e.message !== 'signed out') m.insertAdjacentHTML('afterbegin', `<div class="banner">${icon('alert')}<div>${esc(e.message)}</div></div>`);
  }

  const LOGIN_ERRORS = {
    access_denied: 'GitHub sign-in was cancelled.',
    invalid_state: 'That sign-in link expired or did not start here. Please try again.',
    github_failed: 'GitHub sign-in failed. Please try again.',
    account_disabled: 'Your account has been disabled. Contact an admin.',
    server_error: 'Something went wrong on our side. Please try again.',
  };

  function renderLogin() {
    const code = new URLSearchParams(location.search).get('error');
    if (code) history.replaceState(null, '', location.pathname + location.hash);
    app.innerHTML = `
      <div class="login-wrap"><div class="login">
        <img class="banner-img" src="${asset('banner.webp')}" width="1200" height="427" alt="Pandora: automate PR, test and deploy">
        <div class="pad">
          <h1>Sign in to Pandora</h1>
          <p>AI review, tests on UAT and merges for every pull request.</p>
          <div class="error">${esc(code ? LOGIN_ERRORS[code] || 'Sign-in failed.' : '')}</div>
          <a class="btn gh" href="/auth/github/login">${icon('github')}Continue with GitHub</a>
          <p class="fine">New accounts need an admin's approval before they can see anything.</p>
        </div>
      </div></div>`;
  }

  // ---------- PR tables ----------
  function prTable(prs, { author = false, reviewers = false } = {}, emptyText = 'Nothing here yet.') {
    if (!prs.length) return `<div class="card">${emptyState(emptyText, '')}</div>`;
    const rows = prs.map((p) => `
      <tr class="click" data-id="${p.id}">
        <td><div class="pr-cell"><a href="#/pr/${p.id}">${esc(p.title) || '(no title)'}</a>
          <span class="sub">${repoTag(p.repo, p.number)}${p.latest_run ? `<span class="mono">${short(p.latest_run.sha)}</span>` : ''}</span></div></td>
        ${author ? `<td class="hide-sm"><span class="person">${avatar(p.author, '', 'xs')}${esc(p.author)}</span></td>` : ''}
        ${reviewers ? `<td class="hide-sm">${p.reviewers.length ? `<span class="av-stack" title="${esc(p.reviewers.join(', '))}">${p.reviewers.slice(0, 4).map((r) => avatar(r, '', 'xs')).join('')}</span>${p.reviewers.length > 4 ? ` <span class="subtle small">+${p.reviewers.length - 4}</span>` : ''}` : '<span class="subtle">–</span>'}</td>` : ''}
        <td>${prStatus(p)}</td>
        <td class="subtle nowrap hide-sm" title="${esc(when(prUpdated(p)))}">${esc(ago(prUpdated(p)))}</td>
      </tr>`).join('');
    return `<div class="card table-wrap"><table><thead><tr><th>Pull request</th>${author ? '<th class="hide-sm">Author</th>' : ''}${reviewers ? '<th class="hide-sm">Reviewers</th>' : ''}<th>Status</th><th class="hide-sm">Updated</th></tr></thead><tbody id="prrows">${rows}</tbody></table></div>`;
  }

  function wireRows() {
    const tb = $('prrows');
    if (tb) tb.onclick = (e) => { const tr = e.target.closest('tr[data-id]'); if (tr && !e.target.closest('a')) location.hash = '#/pr/' + tr.dataset.id; };
  }

  // A list page: shell once, then (re)load only the table so filters keep their state.
  async function listPage(rid, key, title, sub, url, opts, withFilter) {
    let filter = withFilter ? 'open' : '';
    const seg = withFilter ? `<div class="seg" role="group" aria-label="State">${[['open', 'Open'], ['merged', 'Merged'], ['closed', 'Closed'], ['', 'All']]
      .map(([v, l]) => `<button data-f="${v}" aria-pressed="${v === filter}">${l}</button>`).join('')}</div>` : '';
    shell(key, header(esc(title), sub, seg) + `<div id="listbox">${skeleton()}</div>`);
    const load = async () => {
      try {
        const prs = await api(url + (filter ? '?state=' + filter : ''));
        if (rid !== state.rid) return;
        if (key === 'reviews') paintReviewCount(prs);
        $('listbox').innerHTML = prTable(prs, opts, key === 'reviews' ? 'No pull requests waiting on you' : 'No pull requests here');
        wireRows();
      } catch (e) { if (rid === state.rid) showError(e); }
    };
    document.querySelectorAll('[data-f]').forEach((b) => {
      b.onclick = () => {
        filter = b.dataset.f;
        document.querySelectorAll('[data-f]').forEach((x) => x.setAttribute('aria-pressed', String(x === b)));
        load();
      };
    });
    await load();
    startRefresh(load);
  }

  // ---------- PR detail ----------
  async function renderPR(rid, id, silent = false) {
    stopRefresh();
    if (!silent) shell('', skeleton() + skeleton());
    let data;
    try { data = await api('/api/v1/prs/' + encodeURIComponent(id)); } catch (e) {
      if (rid === state.rid && $('page')) $('page').innerHTML = `<a class="eyebrow" href="#/my">${icon('back', 'sm')}Back</a><div class="card">${emptyState('Could not open this pull request', esc(e.message), 'alert')}</div>`;
      return;
    }
    if (rid !== state.rid) return;
    const { pr, runs, decisions = [], stages = [], can_decide: canDecide = false, decide_stage: decideStage = '' } = data;
    const latest = runs[0];
    const admin = isAdmin(state.user.role) && pr.state === 'open';
    let users = [];
    if (admin) { try { users = await api('/api/v1/admin/users'); } catch (e) { if (e.message === 'signed out') return; } }
    if (rid !== state.rid) return;
    const flash = state.flash || ''; state.flash = '';
    const gh = 'https://github.com/' + pr.repo + '/pull/' + pr.number;
    $('page').innerHTML = `
      <a class="eyebrow" id="back" href="#/my">${icon('back', 'sm')}Back</a>
      <div class="ph"><div class="t"><h1>${esc(pr.title) || '(no title)'}</h1>
        <div class="meta">${prStatus(pr)}${repoTag(pr.repo, pr.number)}<span class="sep">·</span>
          <span class="person">${avatar(pr.author, '', 'xs')}${esc(pr.author)}</span><span class="sep">·</span>
          <span>into <span class="mono">${esc(pr.base_ref || 'main')}</span></span></div></div>
        <div class="toolbar"><a class="btn" href="${esc(gh)}" target="_blank" rel="noopener noreferrer">${icon('github')}View on GitHub</a></div></div>
      ${decideCard(pr, canDecide, admin, decideStage)}
      <div class="cols">
        <div class="stack">
          ${pipelineCard(pr, latest, stages, decisions)}
          <div class="card"><div class="card-h"><h2>AI review history<span class="sub">${runs.length} run${runs.length === 1 ? '' : 's'}</span></h2></div>
            ${runs.length ? runs.map((r, i) => runHTML(r, i === 0, decisions.filter((d) => d.run_id === r.id))).join('') : emptyState('No AI review yet', 'Reviews run when a pull request is opened or updated.')}</div>
        </div>
        <div class="stack side">
          ${reviewersCard(pr, admin, users, flash)}
          <div class="card pad"><h2>Details</h2><dl class="kv">
            <dt>Repository</dt><dd class="mono">${esc(pr.repo)}</dd>
            <dt>Number</dt><dd>#${pr.number}</dd>
            <dt>Base</dt><dd class="mono">${esc(pr.base_ref || 'main')}</dd>
            ${latest ? `<dt>Commit</dt><dd class="mono">${short(latest.sha)}</dd>` : ''}
            <dt>Updated</dt><dd title="${esc(when(prUpdated(pr)))}">${esc(ago(prUpdated(pr)))}</dd>
          </dl></div>
        </div>
      </div>`;
    $('back').onclick = (e) => { if (history.length > 1) { e.preventDefault(); history.back(); } };
    if (canDecide) wireDecision(rid, pr, latest, decideStage);
    if (admin) wireReviewers(rid, pr);
    // while the pipeline is still moving, keep the page current (but never while someone is typing)
    if (pr.state === 'open' && latest && ['queued', 'ai_review', 'ai_passed', 'testing'].includes(latest.status)) {
      startRefresh(() => { const a = document.activeElement; if (a && /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName)) return; renderPR(rid, id, true); }, 10000);
    }
  }

  // Everyone with access sees who the reviewers are. Admins can add and remove them, so one
  // unavailable reviewer never blocks a pull request.
  function reviewersCard(pr, admin, users, flash) {
    const have = new Set(pr.reviewers.map((r) => r.toLowerCase()));
    const sugg = users.filter((u) => u.active && u.role !== 'pending' && u.github_login && !have.has(u.github_login.toLowerCase())
      && u.github_login.toLowerCase() !== pr.author.toLowerCase());
    const chip = (r) => `<span class="chip">${avatar(r, '', 'xs')}<span>@${esc(r)}</span>${admin ? `<button class="x" data-login="${esc(r)}" aria-label="Remove ${esc(r)}" title="Remove ${esc(r)}">${icon('x', 'sm')}</button>` : ''}</span>`;
    return `<div class="card pad" id="reviewers"><h2>Reviewers</h2>
      <div class="chips">${pr.reviewers.length ? pr.reviewers.map(chip).join('') : '<span class="muted">No reviewer assigned.</span>'}</div>
      ${admin ? `<form id="addrev" class="toolbar">
        <input id="revlogin" list="revusers" placeholder="GitHub username" aria-label="Reviewer GitHub username" maxlength="39" autocomplete="off">
        <datalist id="revusers">${sugg.map((u) => `<option value="${esc(u.github_login)}">${esc(u.name)}</option>`).join('')}</datalist>
        <button class="primary sm" type="submit">Add</button></form>` : ''}
      <div class="flash" id="revwarn">${esc(flash)}</div><div class="error" id="reverr"></div></div>`;
  }

  function wireReviewers(rid, pr) {
    const run = async (method, path, body) => {
      $('reverr').textContent = '';
      try {
        const r = await api('/api/v1/admin/prs/' + pr.id + '/reviewers' + path, { method, body: body && JSON.stringify(body) });
        state.flash = r.warning || '';
        if (rid === state.rid) renderPR(rid, pr.id); // reviewers decide who may act: re-render the whole page
      } catch (e) { if (e.message !== 'signed out') $('reverr').textContent = e.message; }
    };
    $('addrev').onsubmit = (e) => { e.preventDefault(); const l = $('revlogin').value.trim(); if (l) run('POST', '', { login: l }); };
    document.querySelectorAll('#reviewers button.x').forEach((b) => { b.onclick = () => run('DELETE', '/' + encodeURIComponent(b.dataset.login)); });
  }

  const DEFAULT_REJECT_REASON = 'PR description and code changes do not match.';
  const DEFAULT_FINAL_REJECT_REASON = 'Not approved after reviewing the changes and test results.';

  // A reviewer is needed at one of two points: the AI could not confirm the PR matches its description
  // ("ai"), or all tests passed and someone decides whether to merge ("final"). The server says which.
  function decideCard(pr, canDecide, admin, stage) {
    if (!stage || pr.state !== 'open') return '';
    const fin = stage === 'final';
    if (!canDecide) {
      const none = pr.reviewers.length === 0;
      return `<div class="banner info">${icon('eye')}<div><strong>${fin ? 'Tests passed. Waiting for a reviewer\'s final decision.' : 'Waiting for human review.'}</strong> ${none ? 'No reviewer is assigned. ' : ''}Only a reviewer assigned to this pull request can approve or reject it.${
        admin ? ' Add a reviewer on the right (you can add yourself).' : ''}</div></div>`;
    }
    return `<div class="decide">
      <h2><span class="ico">${icon(fin ? 'merge' : 'shield')}</span>${fin ? 'Tests passed: approve and merge?' : 'Human review needed'}</h2>
      <p>${fin ? 'All tests passed. Approve to merge this pull request, or reject to close it and tell the author why.'
        : 'The AI could not confirm this pull request matches its description. Approve to let it continue, or reject to close it and tell the author why.'}</p>
      <div class="toolbar"><button class="primary" id="approve">${icon('check')}${fin ? 'Approve and merge' : 'Approve'}</button><button id="reject">Reject…</button></div>
      <div id="rejectbox" class="field" hidden>
        <label for="reason">Reason (posted to the pull request)</label>
        <textarea id="reason" rows="3" maxlength="2000">${esc(fin ? DEFAULT_FINAL_REJECT_REASON : DEFAULT_REJECT_REASON)}</textarea>
        <div class="toolbar"><button class="danger" id="confirmreject">Reject and close PR</button><button class="ghost" id="cancelreject">Cancel</button></div>
      </div>
      <div class="error" id="decerr"></div>
    </div>`;
  }

  function wireDecision(rid, pr, latest) {
    const send = async (decision, reason) => {
      $('decerr').textContent = '';
      document.querySelectorAll('.decide button').forEach((b) => (b.disabled = true));
      try {
        // run_id pins the decision to the exact run on screen: if the PR changed meanwhile, the server refuses.
        await api('/api/v1/prs/' + pr.id + '/decision', { method: 'POST', body: JSON.stringify({ run_id: latest.id, decision, reason }) });
        if (rid === state.rid) renderPR(rid, pr.id);
      } catch (e) {
        if (e.message === 'signed out') return;
        $('decerr').textContent = e.message;
        if (e.body && e.body.open_on_github) { // GitHub will not merge it by itself: a person has to finish it there
          const a = document.createElement('a');
          a.href = 'https://github.com/' + pr.repo + '/pull/' + pr.number;
          a.target = '_blank'; a.rel = 'noopener noreferrer'; a.textContent = ' Open it on GitHub →';
          $('decerr').appendChild(a);
        }
        document.querySelectorAll('.decide button').forEach((b) => (b.disabled = false));
      }
    };
    $('approve').onclick = () => send('approve', '');
    $('reject').onclick = () => { $('rejectbox').hidden = false; $('reject').hidden = true; $('reason').focus(); $('reason').select(); };
    $('cancelreject').onclick = () => { $('rejectbox').hidden = true; $('reject').hidden = false; $('decerr').textContent = ''; };
    $('confirmreject').onclick = () => {
      const reason = $('reason').value.trim();
      if (!reason) { $('decerr').textContent = 'A reason is required to reject.'; return; }
      send('reject', reason);
    };
  }

  // ---- the pipeline: AI review -> tests (smoke, basic, feature) -> final decision, for the latest commit
  const STAGE_TITLES = { smoke: 'Smoke: build and start', basic: 'Basic checks', feature: "Feature tests (this PR's)" };
  const STAGE_SHORT = { smoke: 'Smoke', basic: 'Basic', feature: 'Feature' };
  const mark = (cls, n = '') => ({ ok: icon('check', 'sm'), bad: icon('x', 'sm'), wait: '…', running: '●', warn: '!', skip: '–', idle: n }[cls] ?? '');
  const STAGE_CLASS = { passed: 'ok', failed: 'bad', skipped: 'skip', running: 'running', error: 'warn' };
  const STRIP_WORD = { ok: 'Passed', bad: 'Failed', wait: 'Waiting', running: 'Running', warn: 'Error', skip: 'Skipped', idle: 'Not started' };

  function pipelineCard(pr, latest, stages, decisions) {
    if (!latest) return '';
    const st = latest.status;
    const mine = decisions.filter((d) => d.run_id === latest.id);
    const dec = (stage) => mine.find((d) => d.stage === stage);
    const who = (d) => (d.actor_login === 'Pandora' ? 'Pandora' : '@' + esc(d.actor_login));
    const atAI = ['queued', 'ai_review', 'needs_human', 'blocked', 'error'].includes(st) || (st === 'rejected' && dec('ai') && dec('ai').decision === 'rejected');

    let ai;
    if (st === 'queued' || st === 'ai_review') ai = ['running', 'In progress'];
    else if (st === 'needs_human') ai = ['wait', 'Waiting for a human reviewer'];
    else if (st === 'blocked') ai = ['bad', 'Blocked: critical issues found'];
    else if (st === 'error') ai = ['warn', 'Could not finish: ' + esc(latest.error)];
    else if (st === 'superseded') ai = ['skip', 'Replaced by a newer commit'];
    else if (dec('ai') && dec('ai').decision === 'rejected') ai = ['bad', 'Rejected by ' + who(dec('ai'))];
    else if (dec('ai')) ai = ['ok', 'Approved by ' + who(dec('ai')) + ' after human review'];
    else ai = ['ok', 'Passed'];

    const mystages = ['smoke', 'basic', 'feature'].map((n) => stages.find((x) => x.run_id === latest.id && x.name === n)).filter(Boolean);
    let tests;
    if (atAI || st === 'superseded') tests = ['idle', 'Not started'];
    else if (st === 'ai_passed') tests = ['wait', 'Waiting to start'];
    else if (st === 'testing') tests = ['running', mystages.length ? 'Running' : 'Waiting for its turn'];
    else if (st === 'tests_failed') tests = ['bad', 'Failed'];
    else if (st === 'test_error') tests = ['warn', 'Could not run: ' + esc(latest.error)];
    else tests = mystages.length && mystages.every((x) => x.status === 'skipped') ? ['skip', 'Skipped'] : ['ok', 'Passed'];

    let fin;
    if (st === 'tests_passed') fin = ['wait', 'Waiting for a reviewer to approve and merge'];
    else if (st === 'approved') fin = ['ok', 'Approved and merged by ' + (dec('final') ? who(dec('final')) : 'a reviewer')];
    else if (st === 'rejected' && dec('final')) fin = ['bad', 'Rejected by ' + who(dec('final'))];
    else if (st === 'tests_failed') fin = ['bad', 'Closed by Pandora because the tests failed'];
    else fin = ['idle', 'Not reached'];

    // The stage strip: one node per stage, a test stage without a record inherits the tests' overall state.
    const testNode = (n) => {
      const rec = mystages.find((x) => x.name === n);
      if (rec) return STAGE_CLASS[rec.status] || 'idle';
      return { ok: 'skip', skip: 'skip', running: 'wait', bad: 'skip', warn: 'skip' }[tests[0]] || 'idle';
    };
    const nodes = [['AI review', ai[0]], ...['smoke', 'basic', 'feature'].map((n) => [STAGE_SHORT[n], testNode(n)]), ['Merge', fin[0]]];
    const strip = `<div class="flow" role="list" aria-label="Pipeline stages">${nodes.map(([label, c], i) =>
      `<div class="st ${c}" role="listitem"><span class="dot" aria-hidden="true">${mark(c, i + 1)}</span><div class="lab">${label}<span>${STRIP_WORD[c]}</span></div></div>`).join('')}</div>`;

    const sub = mystages.map((x) => {
      const cls = STAGE_CLASS[x.status] || 'idle';
      const time = x.duration_ms >= 1000 ? '<span class="dur">' + (x.duration_ms / 1000).toFixed(x.duration_ms < 10000 ? 1 : 0) + 's</span>' : '';
      const detail = x.status === 'failed' ? `<pre class="log">${esc(x.detail)}</pre>` : x.detail ? `<div class="muted small">${esc(x.detail.split('\n')[0])}</div>` : '';
      return `<li class="step ${cls}"><span class="dot s" aria-hidden="true">${mark(cls)}</span><div><span class="ttl">${esc(STAGE_TITLES[x.name])}</span> <span class="muted">${esc(x.status)}</span>${time}${detail}</div></li>`;
    }).join('');
    const step = ([c, text], title, extra = '') => `<li class="step ${c}"><span class="dot" aria-hidden="true">${mark(c)}</span><div><span class="ttl">${title}</span> <span class="why">· ${text}</span>${extra}</div></li>`;
    return `<div class="card" id="pipeline"><div class="card-h"><h2>Pipeline</h2><span class="grow"></span><span class="subtle small">${icon('commit', 'sm')}</span><span class="mono subtle">${short(latest.sha)}</span></div>
      ${strip}
      <ol class="steps">${step(ai, 'AI review')}${step(tests, 'Tests', sub ? `<ul class="substeps">${sub}</ul>` : '')}${step(fin, 'Final decision')}</ol></div>`;
  }

  function runHTML(r, latest, decisions = []) {
    let rep = null;
    try { rep = r.report ? JSON.parse(r.report) : null; } catch {}
    const list = (arr) => arr && arr.length ? '<ul>' + arr.map((x) => `<li>${x}</li>`).join('') + '</ul>' : '';
    let body = '';
    if (r.error) body += `<div class="error">${esc(r.error)}</div>`;
    if (rep) {
      body += `<div class="summary">${esc(rep.summary)}</div>`;
      if (rep.sensitive_files && rep.sensitive_files.length) body += '<h3>Build/deployment files changed (manual approval required)</h3>' + list(rep.sensitive_files.map((f) => `<span class="mono">${esc(f)}</span>`));
      if (rep.unrelated_changes && rep.unrelated_changes.length) body += '<h3>Unrelated changes</h3>' + list(rep.unrelated_changes.map(esc));
      if (rep.issues && rep.issues.length) body += '<h3>Issues</h3>' + list(rep.issues.map((i) => `<span class="sev ${esc(String(i.severity).toLowerCase())}">${esc(i.severity)}</span><span class="mono">${esc(i.file)}</span>: ${esc(i.description)}`));
      if (rep.env_var_changes && rep.env_var_changes.length) body += '<h3>Env var changes</h3>' + list(rep.env_var_changes.map((v) => `<span class="mono">${esc(v)}</span>`));
      if (rep.has_migrations) body += '<p><span class="badge b-amber">Database migrations detected</span></p>';
      if (rep.missing_tests) body += '<p class="muted">No tests accompany these changes.</p>';
    }
    for (const d of decisions) {
      let title;
      if (d.stage === 'tests') title = 'Closed by Pandora: tests failed'; // not a person: no @
      else if (d.decision === 'approved') title = (d.stage === 'final' ? 'Approved and merged by @' : 'Approved by @') + esc(d.actor_login);
      else title = 'Rejected by @' + esc(d.actor_login);
      body += `<div class="decision ${d.decision}"><strong>${title}</strong>
        <span class="subtle small">${esc(when(d.created_at))}</span>${d.reason ? `<div>${esc(d.reason)}</div>` : ''}</div>`;
    }
    return `<div class="run ${latest ? '' : 'old'}"><div class="head">${badge(r.status)}<span class="mono">${short(r.sha)}</span>
      <span class="subtle small">${esc(when(r.created_at))}</span>${latest ? '<span class="badge b-purple nodot">Latest</span>' : ''}</div>${body}</div>`;
  }

  // ---------- settings ----------
  function renderSettings() {
    stopRefresh();
    const u = state.user, cur = theme.get();
    shell('settings', header('Settings', 'Your profile comes from GitHub. Appearance is saved in this browser.') + `
      ${u.role === 'pending' ? `<div class="banner">${icon('alert')}<div><strong>Awaiting approval.</strong> An admin needs to approve your account before you can see pull requests. You can already sign in and change your theme.</div></div>` : ''}
      <div class="card pad">
        <div class="profile">
          ${avatar(u.github_login, u.avatar_url, 'lg')}
          <div><strong>${esc(u.name || u.github_login)}</strong><a href="https://github.com/${encodeURIComponent(u.github_login)}" target="_blank" rel="noopener noreferrer">@${esc(u.github_login)}</a>
            <span class="badge b-${ROLE_TONE[u.role] || 'grey'} nodot role-pill">${esc(roleLabel(u.role))}</span></div>
        </div>
        <dl class="kv">
          <dt>GitHub username</dt><dd>${esc(u.github_login)}</dd>
          <dt>Name</dt><dd>${esc(u.name) || '<span class="muted">not set on GitHub</span>'}</dd>
          <dt>Email</dt><dd>${esc(u.email) || '<span class="muted">not shared by GitHub</span>'}</dd>
          <dt>Member since</dt><dd>${esc(when(u.created_at))}</dd>
          <dt>Last sign-in</dt><dd>${esc(when(u.last_login_at))}</dd>
        </dl>
        <p class="subtle small">These details are refreshed from GitHub each time you sign in and can't be edited here.</p>
      </div>
      <div class="card pad">
        <h2>Appearance</h2><p class="muted">Choose a theme, or follow your system setting.</p>
        <div class="seg" role="group" aria-label="Theme">
          ${['system', 'light', 'dark'].map((t) => `<button data-theme-btn="${t}" aria-pressed="${cur === t}">${t[0].toUpperCase() + t.slice(1)}</button>`).join('')}
        </div>
      </div>`);
    document.querySelectorAll('[data-theme-btn]').forEach((b) => {
      b.onclick = () => {
        theme.set(b.dataset.themeBtn);
        document.querySelectorAll('[data-theme-btn]').forEach((x) => x.setAttribute('aria-pressed', String(x === b)));
      };
    });
  }

  // ---------- admin ----------
  const ADMIN_TITLES = { overview: ['Overview', 'Pull request activity across every repository Pandora watches.'],
    prs: ['All pull requests', 'Every tracked pull request. Filter by state, repository, author or reviewer.'],
    users: ['Users', 'Approve new accounts and manage roles.'] };
  function adminShell(sub, inner, actions = '') {
    const [t, s] = ADMIN_TITLES[sub];
    shell(sub === 'overview' ? 'admin' : 'admin-' + sub, header(t, s, actions) + inner);
  }

  async function renderAdmin(rid, sub) {
    stopRefresh();
    if (!isAdmin(state.user.role)) { location.hash = '#/my'; return; }
    if (sub === 'prs') return adminPRs(rid);
    if (sub === 'users') return adminUsers(rid);
    return adminOverview(rid);
  }

  async function adminOverview(rid) {
    adminShell('overview', `<div id="ov">${skeleton()}</div>`, `<button id="syncbtn" disabled>${icon('sync')}Sync now</button>`);
    const load = async () => {
      try {
        const [s, sync] = await Promise.all([api('/api/v1/admin/stats'), api('/api/v1/admin/sync')]);
        if (rid !== state.rid) return;
        $('ov').innerHTML = overviewHTML(s, sync);
        $('chartbox').appendChild(weeklyChart(s.weekly));
        const btn = $('syncbtn');
        btn.disabled = !sync.enabled || sync.running;
        btn.onclick = async () => { btn.disabled = true; try { await api('/api/v1/admin/sync', { method: 'POST' }); setTimeout(load, 1500); } catch (e) { showError(e); btn.disabled = false; } };
      } catch (e) { if (rid === state.rid) showError(e); }
    };
    await load();
    startRefresh(load);
  }

  const AI_ORDER = ['tests_passed', 'testing', 'ai_passed', 'needs_human', 'blocked', 'error', 'test_error', 'tests_failed', 'ai_review', 'queued', 'none'];
  function barTable(rows, total) {
    return rows.length ? `<table class="bars"><tbody>${rows.map(([name, n, extra]) => `
      <tr><td>${name}</td><td><progress max="${Math.max(total, 1)}" value="${n}" aria-label="${n}"></progress></td><td>${n}${extra ? ` <span class="subtle small">${esc(extra)}</span>` : ''}</td></tr>`).join('')}</tbody></table>`
      : emptyState('No data yet', '');
  }
  const person = (login) => `<span class="person">${avatar(login, '', 'xs')}${esc(login)}</span>`;

  function overviewHTML(s, sync) {
    const aiRows = AI_ORDER.filter((k) => s.by_ai_status[k]).map((k) => [badge(k), s.by_ai_status[k]]);
    const maxA = Math.max(1, ...(s.top_authors.map((a) => a.total)));
    const maxR = Math.max(1, ...(s.awaiting_review.map((a) => a.open)));
    const maxP = Math.max(1, ...(s.by_repo.map((a) => a.total)));
    const syncMsg = !sync.enabled ? 'Backfill needs the GitHub App.' : sync.running ? 'Syncing from GitHub…'
      : sync.finished_at ? `Last sync ${ago(sync.finished_at)}: ${sync.prs} pull requests${sync.error ? ' (some repos failed)' : ''}.` : 'Not synced since start.';
    const kpis = [['Open', s.open], ['Merged', s.merged], ['Closed unmerged', s.closed], ['Open drafts', s.drafts], ['Avg time to merge', hours(s.avg_hours_to_merge)]];
    return `
      <div class="kpis">${kpis.map(([l, n]) => `<div class="kpi"><div class="l">${esc(l)}</div><div class="n">${esc(n)}</div></div>`).join('')}</div>
      <div class="card"><div class="card-h"><h2>Pull requests per week<span class="sub">last 12 weeks</span></h2></div><div class="card-b" id="chartbox"></div></div>
      <div class="grid2">
        <div class="card"><div class="card-h"><h2>Pipeline status<span class="sub">open PRs</span></h2></div><div class="card-b">${barTable(aiRows, s.open)}</div></div>
        <div class="card"><div class="card-h"><h2>Waiting on reviewer<span class="sub">open PRs</span></h2></div><div class="card-b">${barTable(s.awaiting_review.map((a) => [person(a.name), a.open]), maxR)}</div></div>
        <div class="card"><div class="card-h"><h2>Top authors<span class="sub">all tracked PRs</span></h2></div><div class="card-b">${barTable(s.top_authors.map((a) => [person(a.name), a.total, a.open ? a.open + ' open' : '']), maxA)}</div></div>
        <div class="card"><div class="card-h"><h2>By repository</h2></div><div class="card-b">${barTable(s.by_repo.map((a) => [repoTag(a.name), a.total, a.open ? a.open + ' open' : '']), maxP)}</div></div>
      </div>
      <p class="subtle small">${esc(syncMsg)} Covers the last ${sync.days || 90} days. New activity arrives live through webhooks.</p>`;
  }

  // Grouped bars: opened vs merged per week. One axis, thin rounded bars, a legend,
  // a hover/focus tooltip, and a table view so no value depends on hover or color.
  const SVGNS = 'http://www.w3.org/2000/svg';
  const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
  const weekLabel = (w) => MONTHS[Number(w.slice(5, 7)) - 1] + ' ' + Number(w.slice(8, 10));
  function svg(tag, attrs, parent) {
    const el = document.createElementNS(SVGNS, tag);
    for (const k in attrs) el.setAttribute(k, attrs[k]);
    if (parent) parent.appendChild(el);
    return el;
  }

  function weeklyChart(weeks) {
    const wrap = document.createElement('div');
    wrap.className = 'chart';
    const W = 720, H = 220, L = 30, R = 6, T = 8, B = 24, pw = W - L - R, ph = H - T - B;
    const peak = Math.max(0, ...weeks.map((w) => Math.max(w.opened, w.merged)));
    const step = Math.max(1, Math.ceil(peak / 4)), max = step * 4;
    const y = (v) => T + ph - (v / max) * ph;

    const legend = document.createElement('div');
    legend.className = 'legend';
    legend.innerHTML = '<span><i class="s1"></i>Opened</span><span><i class="s2"></i>Merged</span>';
    wrap.appendChild(legend);

    const root = svg('svg', { viewBox: `0 0 ${W} ${H}`, role: 'group', 'aria-label': 'Pull requests opened and merged per week' }, wrap);
    for (let v = 0; v <= max; v += step) {
      svg('line', { class: 'gridline', x1: L, x2: W - R, y1: y(v), y2: y(v) }, root);
      svg('text', { class: 'tick', x: L - 6, y: y(v) + 4, 'text-anchor': 'end' }, root).textContent = v;
    }
    const slot = pw / weeks.length, bw = 11, gap = 2;
    const tip = document.createElement('div');
    tip.className = 'tip';
    tip.hidden = true;
    wrap.appendChild(tip);

    const bar = (x, v, cls, parent) => { // 4px rounded data-end, flat on the baseline
      if (!v) return;
      const h = y(0) - y(v), r = Math.min(4, h, bw / 2);
      svg('path', { class: 'bar ' + cls, d: `M${x},${y(0)} v${-(h - r)} a${r},${r} 0 0 1 ${r},${-r} h${bw - 2 * r} a${r},${r} 0 0 1 ${r},${r} v${h - r} z` }, parent);
    };
    const show = (rect, w) => {
      tip.replaceChildren();
      const head = document.createElement('div');
      head.className = 'muted';
      head.textContent = 'Week of ' + weekLabel(w.week);
      tip.appendChild(head);
      [['s1', w.opened, 'opened'], ['s2', w.merged, 'merged']].forEach(([c, n, name]) => {
        const row = document.createElement('div'), key = document.createElement('span'), val = document.createElement('strong'), lab = document.createElement('span');
        row.className = 'row'; key.className = 'key ' + c; val.textContent = n; lab.className = 'muted'; lab.textContent = name;
        row.append(key, val, lab);
        tip.appendChild(row);
      });
      const wr = wrap.getBoundingClientRect(), rr = rect.getBoundingClientRect();
      tip.hidden = false;
      tip.style.left = Math.min(Math.max(rr.left - wr.left + rr.width / 2, 60), wr.width - 60) + 'px'; // CSSOM: allowed under CSP
    };

    weeks.forEach((w, i) => {
      const g = svg('g', { class: 'week' }, root), x0 = L + i * slot, gx = x0 + (slot - (2 * bw + gap)) / 2;
      bar(gx, w.opened, 's1', g);
      bar(gx + bw + gap, w.merged, 's2', g);
      const hit = svg('rect', { class: 'hit', x: x0, y: T, width: slot, height: ph, tabindex: 0, role: 'img',
        'aria-label': `Week of ${weekLabel(w.week)}: ${w.opened} opened, ${w.merged} merged` }, g);
      hit.addEventListener('pointerenter', () => show(hit, w));
      hit.addEventListener('pointermove', () => show(hit, w));
      hit.addEventListener('focus', () => show(hit, w));
      hit.addEventListener('pointerleave', () => { tip.hidden = true; });
      hit.addEventListener('blur', () => { tip.hidden = true; });
      if (i % 2 === 0) svg('text', { class: 'tick', x: x0 + slot / 2, y: H - 6, 'text-anchor': 'middle' }, root).textContent = weekLabel(w.week);
    });

    const det = document.createElement('details');
    det.className = 'table-view';
    det.innerHTML = `<summary>Show as table</summary><table><thead><tr><th>Week of</th><th>Opened</th><th>Merged</th></tr></thead><tbody>${
      weeks.map((w) => `<tr><td>${esc(weekLabel(w.week))}</td><td>${w.opened}</td><td>${w.merged}</td></tr>`).join('')}</tbody></table>`;
    wrap.appendChild(det);
    return wrap;
  }

  async function adminPRs(rid) {
    const searchBox = (id, ph, label) => `<label class="search">${icon('search', 'sm')}<input id="${id}" placeholder="${ph}" aria-label="${label}"></label>`;
    adminShell('prs', `<div class="toolbar filters">
      <select id="f-state" aria-label="State"><option value="">All states</option><option value="open">Open</option><option value="merged">Merged</option><option value="closed">Closed</option></select>
      ${searchBox('f-repo', 'Repo (org/name)', 'Repository')}${searchBox('f-author', 'Author', 'Author')}${searchBox('f-reviewer', 'Reviewer', 'Reviewer')}
      <span class="grow"></span><span class="subtle small" id="count"></span></div><div id="listbox">${skeleton()}</div>`);
    const load = async () => {
      const q = new URLSearchParams();
      for (const [k, id] of [['state', 'f-state'], ['repo', 'f-repo'], ['author', 'f-author'], ['reviewer', 'f-reviewer']]) {
        const v = $(id).value.trim(); if (v) q.set(k, v);
      }
      q.set('limit', '200');
      try {
        const prs = await api('/api/v1/admin/prs?' + q);
        if (rid !== state.rid) return;
        $('listbox').innerHTML = prTable(prs, { author: true, reviewers: true }, 'No pull requests match these filters');
        $('count').textContent = prs.length === 200 ? 'Showing the latest 200' : prs.length + ' pull request' + (prs.length === 1 ? '' : 's');
        wireRows();
      } catch (e) { if (rid === state.rid) showError(e); }
    };
    let t;
    $('f-state').onchange = load;
    ['f-repo', 'f-author', 'f-reviewer'].forEach((id) => { $(id).oninput = () => { clearTimeout(t); t = setTimeout(load, 300); }; });
    await load();
    startRefresh(load);
  }

  // Every button below comes from `perms`, which the server computes for the signed-in admin and
  // enforces again on each request: admins can approve and promote; only the super-admin can
  // demote, deactivate or delete; nobody can change the super-admin.
  async function adminUsers(rid) {
    adminShell('users', `<div class="error" id="err"></div><div id="listbox">${skeleton()}</div>`);
    let users;
    try { users = await api('/api/v1/admin/users'); } catch (e) { return showError(e); }
    if (rid !== state.rid) return;
    const pending = users.filter((u) => u.role === 'pending' && u.active).length;
    const isSuper = state.user.role === 'superadmin';
    const row = (u) => {
      const p = u.perms || { roles: [], active: false, delete: false };
      const opts = [u.role, ...p.roles];
      const canEdit = p.roles.length > 0 || p.active;
      const actions = [];
      if (u.role === 'pending' && p.roles.includes('user')) actions.push('<button class="primary sm approve">Approve</button>');
      if (u.role === 'user' && p.roles.includes('admin')) actions.push('<button class="sm promote">Make admin</button>');
      if (canEdit) actions.push('<button class="sm save">Save</button>');
      if (p.delete) actions.push('<button class="ghost sm del">Delete</button>');
      const none = u.id === state.user.id ? 'you' : u.role === 'superadmin' ? 'owner' : '–';
      return `<tr data-id="${u.id}" data-login="${esc(u.github_login)}">
        <td><span class="person">${avatar(u.github_login, u.avatar_url)}<span><strong>${esc(u.github_login || '(not signed in yet)')}</strong>
          ${u.role === 'superadmin' ? ' <span class="badge b-purple nodot">Super-admin</span>' : ''}${u.active ? '' : ' <span class="badge b-red nodot">Deactivated</span>'}
          <br><span class="subtle small">${esc(u.name)}${u.email ? ' · ' + esc(u.email) : ''}</span></span></span></td>
        <td><select name="role" aria-label="Role" ${p.roles.length ? '' : 'disabled'}>${opts.map((r) => `<option value="${r}" ${u.role === r ? 'selected' : ''}>${esc(roleLabel(r))}</option>`).join('')}</select></td>
        <td><input type="checkbox" name="active" aria-label="Active" ${u.active ? 'checked' : ''} ${p.active ? '' : 'disabled'}></td>
        <td class="subtle hide-sm nowrap">${esc(ago(u.last_login_at)) || '–'}</td>
        <td><div class="toolbar">${actions.length ? actions.join('') : `<span class="subtle">${none}</span>`}</div></td></tr>`;
    };
    $('listbox').innerHTML = `${pending ? `<div class="banner">${icon('alert')}<div><strong>${pending} account${pending === 1 ? '' : 's'} awaiting approval.</strong></div></div>` : ''}
      <p class="muted">${isSuper ? 'You are the super-admin: you can change any role, deactivate accounts and delete them.'
        : 'Admins can approve pending accounts and promote users to admin. Demoting, deactivating or deleting accounts is for the super-admin.'}</p>
      <div class="card table-wrap"><table><thead><tr><th>Account</th><th>Role</th><th>Active</th><th class="hide-sm">Last sign-in</th><th></th></tr></thead><tbody>
      ${users.map(row).join('')}
      </tbody></table></div>`;
    $('listbox').querySelector('tbody').onclick = async (e) => {
      const btn = e.target.closest('button'); if (!btn) return;
      const tr = btn.closest('tr'), q = (n) => tr.querySelector('[name=' + n + ']');
      const url = '/api/v1/admin/users/' + tr.dataset.id;
      try {
        if (btn.classList.contains('del')) {
          if (!confirm('Delete the account for ' + tr.dataset.login + '?\n\nThey lose access immediately. Their pull requests stay. If they sign in with GitHub again they start over as pending (deactivate instead to keep them out).')) return;
          await api(url, { method: 'DELETE' });
          return adminUsers(rid);
        }
        if (btn.classList.contains('approve')) q('role').value = 'user';
        if (btn.classList.contains('promote')) q('role').value = 'admin';
        await api(url, { method: 'PATCH', body: JSON.stringify({ role: q('role').value, active: q('active').checked }) });
        $('err').textContent = '';
        if (!btn.classList.contains('save')) return adminUsers(rid); // re-sort and refresh the buttons
        btn.textContent = 'Saved'; setTimeout(() => (btn.textContent = 'Save'), 1200);
      } catch (err) { $('err').textContent = err.message; }
    };
  }

  // ---------- routing ----------
  async function route() {
    const rid = ++state.rid;
    stopRefresh();
    if (!state.user) {
      try { state.user = await api('/auth/me'); } catch { return; } // api() already showed the login page
      if (rid !== state.rid) return;
    }
    const [a = '', b = ''] = location.hash.replace(/^#\/?/, '').split('/');
    if (state.user.role === 'pending') return renderSettings();
    switch (a) {
      case '': case 'my': return listPage(rid, 'my', 'My pull requests', 'Pull requests you opened, and where each one is in the pipeline.', '/api/v1/me/prs', { reviewers: true }, true);
      case 'reviews': return listPage(rid, 'reviews', 'To review', 'Open pull requests where you are a reviewer.', '/api/v1/me/reviews', { author: true }, false);
      case 'settings': return renderSettings();
      case 'admin': return renderAdmin(rid, b);
      case 'pr': return renderPR(rid, b);
      default: location.hash = '#/my';
    }
  }

  window.addEventListener('hashchange', route);
  route();
})();
