// Cirak dashboard sessions-list script (ADR-023 A1.6, D34). Loaded after dashboard.js on the sessions page only.
// GET only; server values go in through textContent or setAttribute; no markup is built from data.
(function () {
  'use strict';
  var D = window.cirakDash;
  if (!D) { return; }
  var doc = document, el = D.el, clear = D.clear, byId = D.byId;
  function safeHref(href) { return typeof href === 'string' && href.indexOf('/session/') === 0 ? href : ''; }

  // JS-4: filters, state in the URL
  var query = D.query, archived = D.archived;
  var fq = byId('f-q'), fstate = byId('f-state'), fharness = byId('f-harness');
  function applySessionFilter() {
    var live = byId('live');
    var q = fq.value.slice(0, 64), state = fstate.value, harness = fharness.value;
    if (live) {
      // one table: the session rows are filtered, and a group header row whose rows are all hidden is hidden with them (ADR-023 A2 S3)
      // the Agents table (D78) and the repository groups are two tbody elements: both are filtered
      var sessionRows = [], groupRows = [];
      live.querySelectorAll('tr').forEach(function (r) {
        if (r.getAttribute('data-state')) { sessionRows.push(r); }
        else if (r.getAttribute('data-group')) { groupRows.push(r); }
      });
      if (sessionRows.length) {
        D.filterRows(sessionRows, q.toLowerCase(), state, harness);
        groupRows.forEach(function (gr) {
          var group = gr.getAttribute('data-group');
          var shown = false;
          sessionRows.forEach(function (r) { if (r.getAttribute('data-group') === group && !r.hidden) { shown = true; } });
          gr.hidden = !shown;
        });
      }
    }
    D.writeUrl(q, state, harness);
  }
  if (fq && fstate && fharness) {
    fq.value = (query.q || '').slice(0, 64);
    fstate.value = D.allowed(fstate, query.state || '');
    fharness.value = D.allowed(fharness, query.harness || '');
    D.show(byId('filters'));
    [fq, fstate, fharness].forEach(function (c) { c.addEventListener('input', applySessionFilter); c.addEventListener('change', applySessionFilter); });
    applySessionFilter();
  }

  // the sessions list, rebuilt from the model: grouped by repository (the session's root) exactly as the server groups it (groups.go): the groups
  // are ordered by the newest activity of their rows (newest first, a row without a time is oldest, ties by root), the rows keep the list's order.
  function sessionRow(s) {
    var tr = el('tr');
    tr.setAttribute('data-harness', s.harness);
    tr.setAttribute('data-state', s.state);
    var chip = el('span', s.state_label, D.chipClass(s.state_tone));
    chip.setAttribute('title', s.state);
    tr.appendChild(el('td')).appendChild(chip);
    var td = el('td');
    td.appendChild(el('span', s.harness_name, 'badge'));
    td.appendChild(doc.createTextNode(' '));
    var href = safeHref(s.href);
    function archivedChip() {
      if (s.archived) { td.appendChild(doc.createTextNode(' ')); td.appendChild(el('span', 'Archived', 'chip chip--outline')); }
    }
    if (s.title) {
      if (href) { var a = el('a', s.title); a.setAttribute('href', href); td.appendChild(a); } else { td.appendChild(doc.createTextNode(s.title)); }
      archivedChip();
      td.appendChild(el('br'));
      td.appendChild(el('code', s.id));
    } else {
      if (href) { var b = el('a', s.id); b.setAttribute('href', href); td.appendChild(b); } else { td.appendChild(el('code', s.id)); }
      archivedChip();
    }
    // a non-empty lifecycle root, guard and current execution are text of the title line (empty ones are not shown at all)
    function extra(label, code, text) {
      td.appendChild(el('br'));
      var sp = el('span', null, 'label');
      sp.appendChild(doc.createTextNode(label));
      if (code) { sp.appendChild(el('code', code)); }
      if (text) { sp.appendChild(doc.createTextNode(text)); }
      td.appendChild(sp);
    }
    if (s.lifecycle_root) { extra('Lifecycle root ', s.lifecycle_root); }
    if (s.guard_text && s.guard_text !== 'None') { extra('Guard: ' + s.guard_text); }
    extra('Tokens ' + (s.tokens_text || '\u2014') + ', cost ' + (s.cost_text || '\u2014') + ', branch ' + (s.branch_text || '\u2014'));
    if (s.current_execution) {
      extra('Current execution ', s.current_execution);
      if (s.liveness && s.liveness.badges && s.liveness.badges.length) {
        var live = el('span', null, 'live');
        D.renderLive(live, s.liveness);
        td.appendChild(doc.createTextNode(' '));
        td.appendChild(live);
      }
    }
    tr.appendChild(td);
    var last = el('td');
    if (s.last_activity_iso) {
      var t = el('time', D.rel(s.last_activity_iso));
      t.setAttribute('datetime', s.last_activity_iso);
      t.setAttribute('title', s.last_activity);
      last.appendChild(t);
    } else { last.textContent = '-'; }
    tr.appendChild(last);
    return tr;
  }
  function groupSessions(list) {
    var byRoot = {}, order = [];
    list.forEach(function (s) {
      var g = byRoot[s.root];
      if (!g) {
        // the group label matches the server (groups.go): root_label, disambiguated like the short paths
        var label = s.root ? (s.root_label || s.path_short) : 'No repository path';
        g = { root: s.root, label: label, rows: [], newest: '' }; byRoot[s.root] = g; order.push(g);
      }
      g.rows.push(s);
      if ((s.last_activity_iso || '') > g.newest) { g.newest = s.last_activity_iso; }
    });
    order.sort(function (x, y) {
      if (x.newest !== y.newest) { return x.newest > y.newest ? -1 : 1; }
      return x.root < y.root ? -1 : (x.root > y.root ? 1 : 0);
    });
    return order;
  }
  function groupHeaderRow(g, i) {
    var id = 'grp-' + (i + 1);
    var gr = el('tr', null, 'group-row');
    gr.setAttribute('data-group', id);
    var th = el('th');
    th.setAttribute('colspan', '3');
    th.setAttribute('scope', 'colgroup');
    th.setAttribute('id', id);
    if (g.root) { var sp = el('span', g.label); sp.setAttribute('title', g.root); th.appendChild(sp); } else { th.appendChild(doc.createTextNode(g.label)); }
    th.appendChild(doc.createTextNode(' '));
    th.appendChild(el('span', g.rows.length === 1 ? '1 session' : g.rows.length + ' sessions', 'label'));
    gr.appendChild(th);
    return gr;
  }
  // D78: a session of a configured agent workspace is a row of the Agents table, not of a repository group
  function agentRow(s) {
    var tr = el('tr');
    tr.setAttribute('data-harness', s.harness);
    tr.setAttribute('data-state', s.state);
    var chip = el('span', s.state_label, D.chipClass(s.state_tone));
    chip.setAttribute('title', s.state);
    tr.appendChild(el('td')).appendChild(chip);
    var td = el('td');
    td.appendChild(el('span', s.harness_name, 'badge'));
    td.appendChild(doc.createTextNode(' '));
    var lab = el('span', s.agent_label);
    lab.setAttribute('title', s.root);
    td.appendChild(lab);
    if (s.agent_project) { td.appendChild(doc.createTextNode(' ')); td.appendChild(el('span', s.agent_project, 'chip chip--outline')); }
    td.appendChild(el('br'));
    var href = safeHref(s.href);
    if (href) { var a = el('a', s.title || s.id); a.setAttribute('href', href); td.appendChild(a); } else { td.appendChild(el('code', s.id)); }
    if (s.archived) { td.appendChild(doc.createTextNode(' ')); td.appendChild(el('span', 'Archived', 'chip chip--outline')); }
    if (typeof s.agent_code_href === 'string' && s.agent_code_href.indexOf('https') === 0 && s.agent_code_href.charAt(5) === ':') {
      td.appendChild(doc.createTextNode(' '));
      var c = el('a', 'Open in VS Code', 'nowrap');
      c.setAttribute('href', s.agent_code_href);
      c.setAttribute('rel', 'noopener noreferrer');
      td.appendChild(c);
    }
    tr.appendChild(td);
    var last = el('td');
    if (s.last_activity_iso) {
      var t = el('time', D.rel(s.last_activity_iso));
      t.setAttribute('datetime', s.last_activity_iso);
      t.setAttribute('title', s.last_activity);
      last.appendChild(t);
    } else { last.textContent = '-'; }
    tr.appendChild(last);
    return tr;
  }
  function agentTable(list) {
    var wrap = el('div', null, 'table-wrap');
    wrap.setAttribute('tabindex', '0');
    wrap.setAttribute('role', 'region');
    wrap.setAttribute('aria-labelledby', 'h-agents-cap');
    var table = el('table', null, 'sessions agents');
    var acap = el('caption', 'Agent workspaces', 'visually-hidden');
    acap.setAttribute('id', 'h-agents-cap');
    table.appendChild(acap);
    var head = el('tr');
    ['State', 'Agent', 'Last activity'].forEach(function (t) {
      var th = el('th', t);
      th.setAttribute('scope', 'col');
      head.appendChild(th);
    });
    table.appendChild(el('thead')).appendChild(head);
    var body = el('tbody');
    list.forEach(function (s) { body.appendChild(agentRow(s)); });
    table.appendChild(body);
    wrap.appendChild(table);
    return wrap;
  }
  function sessionTable(list, withAgents) {
    var wrap = el('div', null, 'table-wrap');
    wrap.setAttribute('tabindex', '0');
    wrap.setAttribute('role', 'region');
    // with an Agents table above, the two regions need distinct names (the server does the same)
    wrap.setAttribute('aria-labelledby', withAgents ? 'h-groups-cap' : 'h-main');
    var table = el('table', null, 'sessions');
    var gcap = el('caption', 'Sessions grouped by repository', 'visually-hidden');
    if (withAgents) { gcap.setAttribute('id', 'h-groups-cap'); }
    table.appendChild(gcap);
    var head = el('tr');
    ['State', 'Session', 'Last activity'].forEach(function (t) {
      var th = el('th', t);
      th.setAttribute('scope', 'col');
      head.appendChild(th);
    });
    table.appendChild(el('thead')).appendChild(head);
    var body = el('tbody');
    groupSessions(list).forEach(function (g, i) {
      body.appendChild(groupHeaderRow(g, i));
      g.rows.forEach(function (s) {
        var r = sessionRow(s);
        r.setAttribute('data-group', 'grp-' + (i + 1));
        body.appendChild(r);
      });
    });
    table.appendChild(body);
    wrap.appendChild(table);
    return wrap;
  }
  function stateBlock(heading, text, href, linkText) {
    var d = el('div', null, 'state');
    d.appendChild(el('h2', heading));
    d.appendChild(el('p', text));
    if (href) { var a = el('a', linkText, 'btn'); a.setAttribute('href', href); d.appendChild(a); }
    return d;
  }
  function renderList(m, live) {
    clear(live);
    if (!m.connected) { live.appendChild(stateBlock('No data source', 'No data source is connected.')); return; }
    if (!m.sessions || !m.sessions.length) {
      var base = window.location.pathname === '/sessions' ? '/sessions' : '/';
      live.appendChild(stateBlock('No sessions', 'This Bridge lists no session you may see. Archived sessions are hidden unless you ask for them.',
        archived ? base : base + '?archived=1', archived ? 'Hide archived' : 'Show archived'));
      return;
    }
    var agents = m.sessions.filter(function (s) { return !!s.agent_label; });
    var others = m.sessions.filter(function (s) { return !s.agent_label; });
    if (agents.length) { live.appendChild(agentTable(agents)); }
    if (others.length) { live.appendChild(sessionTable(others, agents.length > 0)); }
    if (m.truncated) { live.appendChild(el('p', m.truncated, 'label')); }
    if (fq && fstate && fharness) { applySessionFilter(); }
  }
  function setStatus(m) {
    var status = byId('status');
    if (!status || !m.count_text) { return; }
    clear(status);
    status.appendChild(doc.createTextNode(m.count_text + ', updated '));
    var iso = new Date().toISOString().replace(/\.\d{3}Z$/, 'Z');
    var t = el('time', D.rel(iso));
    t.setAttribute('datetime', iso);
    t.setAttribute('title', iso.slice(0, 10) + ' ' + iso.slice(11, 19) + 'Z');
    status.appendChild(t);
  }

  // JS-3: poll the JSON model of the list every 5 s
  if (D.app.getAttribute('data-poll') === 'list') {
    D.poll({
      base: 5000,
      url: '/api/state' + (archived ? '?archived=1' : ''),
      render: function (m) {
        var live = byId('live');
        if (live) { renderList(m, live); setStatus(m); }
      }
    });
  }
})();
