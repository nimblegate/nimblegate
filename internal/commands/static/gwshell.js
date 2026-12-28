(function () {
  var shell = document.querySelector('.gw-shell');
  if (!shell) return;
  var KEY = 'gwrail';
  // At phone width the rail is an off-canvas drawer with its own transient
  // data-drawer state; the saved desktop preference does not apply there.
  var PHONE = window.matchMedia('(max-width: 760px)');
  var saved = localStorage.getItem(KEY);
  if (saved && !PHONE.matches) shell.setAttribute('data-rail', saved);

  var SET_DEFAULT = { gwrail: 'expanded', gwfeedinterval: '5', gwtz: 'local', gwtc: 'on', gwday: 'on' };
  var SET_ALLOWED = { gwrail: ['collapsed', 'expanded'], gwfeedinterval: ['0', '5', '15', '30'], gwtz: ['local', 'utc'], gwtc: ['on', 'off'], gwday: ['on', 'off'] };

  document.body.dataset.tc = (localStorage.getItem('gwtc') === 'off') ? 'off' : 'on';

  // Apply the feed auto-refresh interval before htmx processes the DOM. gwshell.js
  // is `defer` and htmx processes on DOMContentLoaded, so this mutation lands first.
  var feed = document.getElementById('feed');
  if (feed) {
    var iv = localStorage.getItem('gwfeedinterval');
    if (SET_ALLOWED.gwfeedinterval.indexOf(iv) === -1) iv = SET_DEFAULT.gwfeedinterval;
    feed.setAttribute('hx-trigger', iv === '0' ? 'load' : 'load, every ' + iv + 's [gwFeedIdle()]');
  }
  // The refresh replaces every row, popovers included: hold it while one is open.
  window.gwFeedIdle = function () {
    try { return !document.querySelector('#feed :popover-open, #feed-older :popover-open'); } catch (e) { return true; }
  };


  // Timezone display: convert every <time class="gw-ts"> from its UTC datetime to
  // the viewer's local zone (default), or restore server/UTC text. Runs on load
  // and after each htmx swap (feed / #stats-results rows are replaced on poll).
  function gwApplyTz(root) {
    var mode = localStorage.getItem('gwtz');
    if (SET_ALLOWED.gwtz.indexOf(mode) === -1) mode = SET_DEFAULT.gwtz;
    // Compact format on narrow viewports: time-only (day-separator carries the
    // date, so the column collapses without losing the date context).
    var compact = window.innerWidth < 600;
    (root || document).querySelectorAll('time.gw-ts').forEach(function (el) {
      if (!el.dataset.utc) el.dataset.utc = el.textContent; // remember the server text
      if (mode === 'utc' && !compact) { el.textContent = el.dataset.utc; return; }
      var d = new Date(el.getAttribute('datetime'));
      if (!isNaN(d.getTime()) && el.classList.contains('gw-ts-t')) {
        el.textContent = d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hour12: false });
      } else if (!isNaN(d.getTime())) {
        var opts = compact
          ? { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }
          : { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false };
        el.textContent = d.toLocaleString(undefined, opts);
      }
    });
  }

  // /feed: client-side severity-bucket filter (BLOCK/WARN/INFO/clean chips)
  // composed (AND) with the text-search input; updates the "N shown" count.
  function gwFeedFilter() {
    var feed = document.getElementById('feed');
    if (!feed) return;
    var active = {};
    document.querySelectorAll('.gw-feedchip').forEach(function (c) {
      active[c.getAttribute('data-feedsev')] = c.getAttribute('aria-pressed') !== 'false';
    });
    var box = document.getElementById('feed-search');
    var q = (box ? box.value : '').trim().toLowerCase();
    var shown = 0;
    document.querySelectorAll('#feed .gw-frow[data-feedsev], #feed-older .gw-frow[data-feedsev]').forEach(function (tr) {
      var b = tr.getAttribute('data-feedsev');
      var sevOK = active[b] !== false;
      var textOK = q === '' || tr.textContent.toLowerCase().indexOf(q) !== -1;
      var show = sevOK && textOK;
      tr.style.display = show ? '' : 'none';
      if (show) shown++;
    });
    var cnt = document.getElementById('feed-count');
    if (cnt) cnt.textContent = q ? (shown + ' shown') : '';
  }

  // Day boxes: the server sends one box of rows; split it into one box per
  // DISPLAYED day (the gwtz setting: local or UTC), so a day and the times in it
  // always agree. Re-runs on load, htmx swap, filter and setting change; without
  // JS the feed is one box. Rows from "Load older" are grouped within #feed-older.
  function pad(n) { return (n < 10 ? '0' : '') + n; }
  function gwDayOf(d, utc) {
    var y = utc ? d.getUTCFullYear() : d.getFullYear();
    var mo = utc ? d.getUTCMonth() : d.getMonth();
    var da = utc ? d.getUTCDate() : d.getDate();
    var dayNum = utc ? Math.floor(d.getTime() / 86400000) : Math.floor((d.getTime() - d.getTimezoneOffset() * 60000) / 86400000);
    return { key: y * 10000 + (mo + 1) * 100 + da, dayNum: dayNum };
  }
  function gwDaySeparators() {
    var off = localStorage.getItem('gwday') === 'off';
    var utc = localStorage.getItem('gwtz') === 'utc';
    var today = gwDayOf(new Date(), utc).dayNum;
    ['feed', 'feed-older'].forEach(function (cid) {
      var c = document.getElementById(cid);
      if (!c) return;
      var rows = Array.prototype.slice.call(c.querySelectorAll('.gw-frow'));
      if (!rows.length) return;
      var old = Array.prototype.slice.call(c.querySelectorAll('.gw-fday'));
      var frag = document.createDocumentFragment();
      var box = null, curKey = null;
      rows.forEach(function (tr) {
        var t = tr.querySelector('time.gw-ts');
        var d = t ? new Date(t.getAttribute('datetime')) : null;
        var info = d && !isNaN(d.getTime()) ? gwDayOf(d, utc) : { key: 0, dayNum: 0 };
        var key = off ? 'all' : info.key;
        if (box === null || key !== curKey) {
          box = document.createElement('div');
          box.className = 'gw-fday';
          if (!off) {
            var head = document.createElement('div');
            head.className = 'gw-fday-head gw-dc-' + (((info.dayNum % 7) + 7) % 7);
            var diff = today - info.dayNum;
            head.textContent = diff === 0 ? 'Today' : diff === 1 ? 'Yesterday' :
              d.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric', year: diff > 300 ? 'numeric' : undefined, timeZone: utc ? 'UTC' : undefined }) + (utc ? ' UTC' : '');
            var n = document.createElement('span');
            n.className = 'gw-fday-n';
            head.appendChild(n);
            box.appendChild(head);
          }
          frag.appendChild(box);
          curKey = key;
        }
        box.appendChild(tr);
      });
      old[0].parentNode.insertBefore(frag, old[0]);
      old.forEach(function (b) { b.remove(); });
      c.querySelectorAll('.gw-fday').forEach(function (b) {
        var shown = Array.prototype.filter.call(b.querySelectorAll('.gw-frow'), function (r) { return r.style.display !== 'none'; }).length;
        b.hidden = shown === 0;
        var n = b.querySelector('.gw-fday-n');
        if (n) n.textContent = shown + (shown === 1 ? ' push' : ' pushes');
      });
    });
  }

  // Policy frames table: text filter + "enabled only"; a group or sub-heading
  // hides when none of its rows are shown. A toggle updates its row's data-on.
  function gwPolicyFrameFilter() {
    var table = document.getElementById('policy-frames');
    if (!table) return;
    var box = document.getElementById('policy-frame-search');
    var q = (box ? box.value : '').trim().toLowerCase();
    var onOnly = !!(document.getElementById('policy-frame-on') || {}).checked;
    var grp = null, sub = null, grpN = 0, subN = 0;
    function close() {
      if (sub) sub.style.display = subN ? '' : 'none';
      if (grp) grp.style.display = grpN ? '' : 'none';
    }
    Array.prototype.forEach.call(table.tBodies[0].rows, function (tr) {
      if (tr.classList.contains('gw-ft-grp')) { if (sub) sub.style.display = subN ? '' : 'none'; sub = null; subN = 0; if (grp) grp.style.display = grpN ? '' : 'none'; grp = tr; grpN = 0; return; }
      if (tr.classList.contains('gw-ft-sub')) { if (sub) sub.style.display = subN ? '' : 'none'; sub = tr; subN = 0; return; }
      var show = (!onOnly || tr.getAttribute('data-on') === '1') && (q === '' || tr.textContent.toLowerCase().indexOf(q) !== -1);
      tr.style.display = show ? '' : 'none';
      if (show) { grpN++; subN++; }
    });
    close();
  }
  ['policy-frame-search', 'policy-frame-on'].forEach(function (id) {
    var el = document.getElementById(id);
    if (el) el.addEventListener('input', gwPolicyFrameFilter);
    if (el) el.addEventListener('change', gwPolicyFrameFilter);
  });
  document.body.addEventListener('change', function (e) {
    var cb = e.target;
    if (!cb.classList || !cb.classList.contains('gw-toggle')) return;
    var tr = cb.closest('tr.gw-ft-row');
    if (tr) tr.setAttribute('data-on', cb.checked ? '1' : '0');
    // A severity override is kept only for an enabled frame.
    var sev = tr && tr.querySelector('select.gw-ft-sev');
    if (sev) sev.disabled = !cb.checked;
  });
  // The severity selector takes the colour of the severity it shows.
  document.body.addEventListener('change', function (e) {
    var s = e.target;
    if (!s.classList || !s.classList.contains('gw-ft-sev')) return;
    s.classList.remove('gw-ft-sev-block', 'gw-ft-sev-warn', 'gw-ft-sev-info');
    s.classList.add('gw-ft-sev-' + s.value.toLowerCase());
  });

  // A button with data-gw-toggle shows or hides the element it names.
  document.body.addEventListener('click', function (e) {
    var btn = e.target.closest && e.target.closest('[data-gw-toggle]');
    if (!btn) return;
    var el = document.getElementById(btn.getAttribute('data-gw-toggle'));
    if (!el) return;
    el.hidden = !el.hidden;
    btn.setAttribute('aria-expanded', el.hidden ? 'false' : 'true');
    if (!el.hidden) { var f = el.querySelector('input:not([type=hidden]),select'); if (f) f.focus(); }
  });
  // Repos: filter cards by name.
  var repoQ = document.getElementById('gw-repos-filter');
  if (repoQ) repoQ.addEventListener('input', function () {
    var q = repoQ.value.trim().toLowerCase();
    document.querySelectorAll('#gw-repocards .gw-repocard').forEach(function (c) {
      c.hidden = q !== '' && (c.getAttribute('data-repo') || '').indexOf(q) === -1;
    });
  });

  // Notification setup: Reveal shows or hides the secret field.
  document.body.addEventListener('click', function (e) {
    var btn = e.target.closest && e.target.closest('[data-notifrail-reveal]');
    if (!btn) return;
    var input = document.getElementById('notifrail-secret');
    if (!input) return;
    var show = input.type === 'password';
    input.type = show ? 'text' : 'password';
    btn.textContent = show ? 'Hide' : 'Reveal';
  });

  // Popovers open under the button that was clicked: name it the anchor (one
  // popover is open at a time, so one name is enough).
  var gwAnchor = null;
  document.body.addEventListener('click', function (e) {
    var btn = e.target.closest ? e.target.closest('[popovertarget]') : null;
    if (!btn || btn.getAttribute('popovertargetaction') === 'hide') return;
    if (gwAnchor && gwAnchor !== btn) gwAnchor.style.removeProperty('anchor-name');
    btn.style.setProperty('anchor-name', '--gw-pop-anchor');
    gwAnchor = btn;
  }, true);

  // Click-to-copy for SHAs that have no commit link. navigator.clipboard needs
  // a secure context and a LAN dashboard is usually plain http, so fall back
  // to a hidden textarea + execCommand.
  document.body.addEventListener('click', function (e) {
    var el = e.target.closest ? e.target.closest('[data-copy]') : null;
    if (!el) return;
    var text = el.getAttribute('data-copy');
    var done = function () {
      el.classList.add('gw-copied');
      setTimeout(function () { el.classList.remove('gw-copied'); }, 1200);
    };
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(done);
      return;
    }
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try { if (document.execCommand('copy')) done(); } catch (err) { /* copy unsupported: the SHA stays selectable */ }
    document.body.removeChild(ta);
  });

  gwApplyTz(document);
  gwFeedFilter();
  gwDaySeparators();
  gwReportFilter();
  // The feed's auto-refresh replaces every row, including a pill or link that
  // still has focus from being clicked. htmx only restores focus to elements
  // with an id, so the focused element just vanishes and the browser jumps to
  // the bottom of the page. Take focus off before the swap, and give it back to
  // the same pill afterwards without scrolling so keyboard use still works.
  var gwRefocusKey = null;
  document.body.addEventListener('htmx:beforeSwap', function (e) {
    var a = document.activeElement;
    if (!e.detail.target || e.detail.target.id !== 'feed' || !a || !a.closest || !a.closest('#feed')) return;
    gwRefocusKey = a.getAttribute('popovertarget') ? a.getAttribute('popovertarget') + '|' + a.className : null;
    a.blur();
  });
  document.body.addEventListener('htmx:afterSwap', function (e) {
    gwApplyTz(e.target); gwFeedFilter(); gwDaySeparators();
    if (gwRefocusKey && e.target && e.target.id === 'feed') {
      var key = gwRefocusKey;
      gwRefocusKey = null;
      var again = Array.prototype.find.call(document.querySelectorAll('#feed [popovertarget]'), function (b) { return b.getAttribute('popovertarget') + '|' + b.className === key; });
      if (again) again.focus({ preventScroll: true });
    }
    // A freshly-run report replaces #report-out; clear any stale filter text so
    // the new rows aren't hidden by the previous query, then (re)apply.
    if (e.target && e.target.id === 'report-out') { var rb = document.getElementById('report-filter'); if (rb) rb.value = ''; }
    gwReportFilter();
  });
  // Surface htmx error responses. htmx's default responseHandling does NOT swap
  // 4xx/5xx responses, so without this a failed POST (duplicate repo name,
  // invalid field, credential save failure, …) is completely silent - the form
  // just appears to do nothing. Show the server's error text in a dismissible
  // banner so the gateway never fails quietly in the UI.
  function gwShowError(msg) {
    var bar = document.getElementById('gw-errbar');
    if (!bar) {
      bar = document.createElement('div');
      bar.id = 'gw-errbar';
      bar.style.cssText = 'position:fixed;top:0;left:0;right:0;z-index:99999;' +
        'padding:10px 16px;cursor:pointer;font:13px/1.45 -apple-system,Segoe UI,Roboto,sans-serif;' +
        'background:var(--gw-error-bg,#3a1d1d);color:var(--gw-error-text,#f8d4d4);' +
        'border-bottom:1px solid var(--gw-error-border,#c33)';
      bar.title = 'click to dismiss';
      bar.addEventListener('click', function () { bar.remove(); });
      document.body.appendChild(bar);
    }
    bar.textContent = msg;
    clearTimeout(bar._t);
    bar._t = setTimeout(function () { if (bar) bar.remove(); }, 8000);
  }
  document.body.addEventListener('htmx:responseError', function (e) {
    var xhr = e.detail && e.detail.xhr;
    var txt = (xhr && (xhr.responseText || '').trim()) || 'Request failed.';
    if (txt.length > 300) txt = txt.slice(0, 300) + '…';
    gwShowError(txt);
  });

  // Re-format timestamps on resize so the compact/full switch flips when the
  // window crosses the 600px breakpoint (mobile rotation, desktop split-screen).
  window.addEventListener('resize', function () { gwApplyTz(document); });

  // /frames page: live text filter + severity chips. Client-only; a frame li
  // shows iff its text matches the search AND its severity chip is active.
  // Subcategories with no visible frames + categories with no visible
  // subcategories collapse out of view. When a filter is active, matching
  // <details> auto-open so hits are visible without manual expand. Scoped to
  // #frames-catalog so it's inert on every other page.
  function gwFrameFilter() {
    var table = document.getElementById('frames-catalog');
    if (!table) return;
    var box = document.getElementById('frame-search');
    var q = (box ? box.value : '').trim().toLowerCase();
    var active = {};
    document.querySelectorAll('.gw-frchip').forEach(function (c) {
      active[c.getAttribute('data-sev')] = c.getAttribute('aria-pressed') !== 'false';
    });
    var grp = null, sub = null, grpN = 0, subN = 0, shown = 0;
    function closeSub() { if (sub) sub.style.display = subN ? '' : 'none'; sub = null; subN = 0; }
    function closeGrp() { closeSub(); if (grp) grp.style.display = grpN ? '' : 'none'; grp = null; grpN = 0; }
    Array.prototype.forEach.call(table.tBodies[0].rows, function (tr) {
      if (tr.classList.contains('gw-ft-grp')) { closeGrp(); grp = tr; return; }
      if (tr.classList.contains('gw-ft-sub')) { closeSub(); sub = tr; return; }
      var sev = tr.getAttribute('data-sev');
      var show = active[sev] !== false && (q === '' || tr.textContent.toLowerCase().indexOf(q) !== -1);
      tr.style.display = show ? '' : 'none';
      if (show) { grpN++; subN++; shown++; }
    });
    closeGrp();
    var cnt = document.getElementById('frame-count');
    if (cnt) cnt.textContent = shown + ' shown';
  }

  var fsearch = document.getElementById('frame-search');
  if (fsearch) {
    fsearch.addEventListener('input', gwFrameFilter);
    document.querySelectorAll('.gw-frchip').forEach(function (c) {
      c.addEventListener('click', function () {
        c.setAttribute('aria-pressed', c.getAttribute('aria-pressed') === 'false' ? 'true' : 'false');
        gwFrameFilter();
      });
    });
    gwFrameFilter();
  }

  document.querySelectorAll('.gw-feedchip').forEach(function (c) {
    c.addEventListener('click', function () {
      c.setAttribute('aria-pressed', c.getAttribute('aria-pressed') === 'false' ? 'true' : 'false');
      gwFeedFilter();
      gwDaySeparators();
    });
  });
  var fbox = document.getElementById('feed-search');
  if (fbox) {
    fbox.addEventListener('input', function () { gwFeedFilter(); gwDaySeparators(); });
  }

  // Feed export: the repo and only-rejects filters change the feed in place,
  // so the export links are rebuilt from the controls when clicked.
  document.querySelectorAll('[data-export-format]').forEach(function (a) {
    a.addEventListener('click', function () {
      var q = new URLSearchParams({ format: a.getAttribute('data-export-format') });
      var repo = document.querySelector('.gw-filters select[name="repo"]');
      if (repo && repo.value) q.set('repo', repo.value);
      var rej = document.querySelector('.gw-filters input[name="rejects"]');
      if (rej && rej.checked) q.set('rejects', '1');
      a.setAttribute('href', '/feed/export?' + q.toString());
    });
  });

  // /events page: text search + repo dropdown + group chips. Same shape as
  // /feed's filter pass - client-only, scoped to #events-list.
  function gwEventsFilter() {
    var table = document.getElementById('events-list');
    if (!table) return;
    var box = document.getElementById('events-search');
    var q = (box ? box.value : '').trim().toLowerCase();
    var repoSel = document.querySelector('[data-events-repo]');
    var wantRepo = repoSel ? repoSel.value : '';
    var active = {};
    document.querySelectorAll('.gw-evchip').forEach(function (c) {
      active[c.getAttribute('data-evgroup')] = c.getAttribute('aria-pressed') !== 'false';
    });
    var shown = 0;
    table.querySelectorAll('tr[data-evgroup]').forEach(function (tr) {
      var g = tr.getAttribute('data-evgroup');
      var groupOK = active[g] !== false;
      var rowRepo = tr.getAttribute('data-repo') || '';
      var repoOK = wantRepo === '' || rowRepo === wantRepo;
      var textOK = q === '' || tr.textContent.toLowerCase().indexOf(q) !== -1;
      var show = groupOK && repoOK && textOK;
      tr.style.display = show ? '' : 'none';
      if (show) shown++;
    });
    var cnt = document.getElementById('events-count');
    if (cnt) cnt.textContent = (q || wantRepo) ? (shown + ' shown') : '';
  }
  var ebox = document.getElementById('events-search');
  if (ebox) {
    ebox.addEventListener('input', gwEventsFilter);
  }
  document.querySelectorAll('.gw-evchip').forEach(function (c) {
    c.addEventListener('click', function () {
      c.setAttribute('aria-pressed', c.getAttribute('aria-pressed') === 'false' ? 'true' : 'false');
      gwEventsFilter();
    });
  });

  // Reports page: live text filter over the rendered .report-row rows in
  // #report-out. Rows arrive via htmx, so this also runs on afterSwap. The box
  // is disabled (with a hint) until a report is loaded - you can't filter rows
  // that aren't there yet.
  function gwReportFilter() {
    var out = document.getElementById('report-out');
    var box = document.getElementById('report-filter');
    if (!out || !box) return;
    var rows = out.querySelectorAll('.report-row');
    var cnt = document.getElementById('report-filter-count');
    var hint = document.getElementById('report-filter-hint');
    if (rows.length === 0) {
      box.disabled = true;
      if (cnt) cnt.textContent = '';
      if (hint) hint.style.display = '';
      return;
    }
    box.disabled = false;
    if (hint) hint.style.display = 'none';
    var q = box.value.trim().toLowerCase();
    var shown = 0;
    rows.forEach(function (row) {
      var ok = q === '' || row.textContent.toLowerCase().indexOf(q) !== -1;
      row.style.display = ok ? '' : 'none';
      if (ok) shown++;
    });
    if (cnt) cnt.textContent = q ? (shown + ' of ' + rows.length) : (rows.length + ' rows');
  }
  var rbox = document.getElementById('report-filter');
  if (rbox) {
    rbox.addEventListener('input', gwReportFilter);
  }
  var erepoSel = document.querySelector('[data-events-repo]');
  if (erepoSel) {
    erepoSel.addEventListener('change', gwEventsFilter);
  }
  gwEventsFilter();

  var toggle = document.querySelector('[data-rail-toggle]');
  if (toggle) toggle.addEventListener('click', function () {
    var next = shell.getAttribute('data-rail') === 'expanded' ? 'collapsed' : 'expanded';
    shell.setAttribute('data-rail', next);
    localStorage.setItem(KEY, next);
  });

  var hide = document.querySelector('[data-rail-hide]');
  if (hide) hide.addEventListener('click', function () {
    shell.setAttribute('data-rail', 'hidden');
    localStorage.setItem(KEY, 'hidden');
  });

  var open = document.querySelector('[data-rail-open]');
  if (open) open.addEventListener('click', function () {
    if (shell.hasAttribute('data-drawer')) shell.removeAttribute('data-drawer');
    else shell.setAttribute('data-drawer', 'open');
  });

  var backdrop = document.querySelector('[data-rail-close]');
  if (backdrop) backdrop.addEventListener('click', function () {
    shell.removeAttribute('data-drawer');
  });

  // Overview clock: the browser's own time, in the Settings timezone choice.
  // Nothing is read from the gateway.
  var clock = document.querySelector('[data-gw-clock]');
  function gwClockTick() {
    var now = new Date();
    var o = { timeZone: localStorage.getItem('gwtz') === 'utc' ? 'UTC' : undefined };
    var p = {};
    new Intl.DateTimeFormat('en-GB', { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric', timeZone: o.timeZone })
      .formatToParts(now).forEach(function (x) { p[x.type] = x.value; });
    var t = now.toLocaleTimeString('en-GB', { hour12: false, timeZone: o.timeZone });
    clock.textContent = p.weekday + ' ' + p.day + ' ' + p.month + ' ' + p.year + ' ' + t + (o.timeZone ? ' UTC' : '');
    clock.setAttribute('datetime', now.toISOString());
  }
  if (clock) { gwClockTick(); setInterval(gwClockTick, 1000); }

  var sel = document.querySelector('[data-repo-switch]');
  if (sel) sel.addEventListener('change', function () {
    var u = new URL(location.href);
    if (this.value) u.searchParams.set('repo', this.value); else u.searchParams.delete('repo');
    location.assign(u.pathname + u.search);
  });

  // Settings page: each <select data-setting="KEY"> reflects + writes localStorage.
  document.querySelectorAll('[data-setting]').forEach(function (el) {
    var key = el.getAttribute('data-setting');
    var cur = localStorage.getItem(key);
    if (SET_ALLOWED[key] && SET_ALLOWED[key].indexOf(cur) === -1) cur = SET_DEFAULT[key] || '';
    if (cur) el.value = cur;
    el.addEventListener('change', function () {
      if (SET_ALLOWED[key] && SET_ALLOWED[key].indexOf(this.value) === -1) return;
      localStorage.setItem(key, this.value);
      if (key === 'gwrail' && !PHONE.matches) shell.setAttribute('data-rail', this.value);
      if (key === 'gwtz') { gwApplyTz(document); gwDaySeparators(); }
      if (key === 'gwtc') document.body.dataset.tc = (this.value === 'off') ? 'off' : 'on';
      if (key === 'gwday') gwDaySeparators();
    });
  });
})();
