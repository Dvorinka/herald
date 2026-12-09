/*
 * herald prototype shell: theme, icons, status marks, sidebar, topbar,
 * command palette, tabs, copy buttons, keyboard navigation.
 * Static mockup only - no network, no storage beyond the theme preference.
 */
(function () {
  "use strict";
  var params = new URLSearchParams(location.search);
  var root = document.documentElement;

  /* ---------- Theme (initial value set by js/theme.js in <head>) ---------- */
  function toggleTheme() {
    var next = root.getAttribute("data-theme") === "dark" ? "light" : "dark";
    root.setAttribute("data-theme", next);
    try { localStorage.setItem("herald-theme", next); } catch (e) { /* private mode */ }
  }

  var ASSETS = "../../../assets/";

  /* ---------- Icons + status marks ---------- */
  function icon(name, cls) {
    var body = (window.HERALD_ICONS || {})[name] || "";
    return '<svg class="i ' + (cls || "") + '" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + body + "</svg>";
  }

  var RING = '<circle cx="6" cy="6" r="4.25" fill="none" stroke="currentColor" stroke-width="1.5"/>';
  var SHAPES = {
    ring: RING,
    "ring-dashed": '<circle cx="6" cy="6" r="4.25" fill="none" stroke="currentColor" stroke-width="1.5" stroke-dasharray="2.35 2.1"/>',
    half: RING + '<path d="M6 1.75A4.25 4.25 0 0 0 6 10.25Z" fill="currentColor"/>',
    "ring-dot": RING + '<circle cx="6" cy="6" r="1.75" fill="currentColor"/>',
    dot: '<circle cx="6" cy="6" r="5" fill="currentColor"/>',
    triangle: '<path d="M6 1.6 10.8 10.2H1.2Z" fill="currentColor" stroke="currentColor" stroke-width="1.2" stroke-linejoin="round"/>',
    square: '<rect x="1.5" y="1.5" width="9" height="9" rx="1.6" fill="currentColor"/>',
    diamond: '<rect x="2.3" y="2.3" width="7.4" height="7.4" rx="1.2" transform="rotate(45 6 6)" fill="currentColor"/>',
    cross: '<path d="M2.6 2.6 9.4 9.4M9.4 2.6 2.6 9.4" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"/>',
    slash: RING + '<path d="M3.2 8.8 8.8 3.2" stroke="currentColor" stroke-width="1.5"/>'
  };
  // status -> [shape, tincture, label]. Shape carries the class of outcome, the tincture reinforces it.
  var STATUS = {
    queued: ["ring", "argent", "Queued"],
    scheduled: ["ring-dashed", "argent", "Scheduled"],
    sending: ["half", "azure", "Sending"],
    sent: ["ring-dot", "azure", "Sent"],
    delivered: ["dot", "vert", "Delivered"],
    delayed: ["triangle", "or", "Delayed"],
    bounced: ["square", "gules", "Bounced"],
    "soft-bounced": ["triangle", "or", "Soft bounce"],
    complained: ["diamond", "purpure", "Complained"],
    failed: ["cross", "gules", "Failed"],
    suppressed: ["slash", "argent", "Suppressed"],
    received: ["dot", "vert", "Received"],
    processed: ["dot", "vert", "Processed"],
    processing: ["half", "azure", "Processing"],
    routed: ["dot", "vert", "Routed"],
    dropped: ["slash", "argent", "Dropped"],
    verified: ["dot", "vert", "Verified"],
    pending: ["ring-dashed", "argent", "Pending"],
    mismatch: ["cross", "gules", "Mismatch"],
    degraded: ["triangle", "or", "Degraded"],
    active: ["dot", "vert", "Active"],
    healthy: ["dot", "vert", "Healthy"],
    failing: ["triangle", "or", "Failing"],
    disabled: ["slash", "argent", "Disabled"],
    revoked: ["slash", "argent", "Revoked"],
    succeeded: ["dot", "vert", "Succeeded"],
    retrying: ["triangle", "or", "Retrying"],
    draft: ["ring-dashed", "argent", "Draft"],
    completed: ["dot", "vert", "Completed"],
    paused: ["ring", "or", "Paused"],
    ok: ["dot", "vert", "Passed"],
    warn: ["triangle", "or", "Warning"],
    error: ["cross", "gules", "Error"],
    info: ["ring-dot", "azure", "Info"],
    neutral: ["ring", "argent", ""],
    attempt: ["ring", "argent", "Attempt"],
    next: ["ring-dashed", "argent", "Next"]
  };
  function mark(status, label) {
    var s = STATUS[status] || STATUS.neutral;
    return '<svg class="mark t-' + s[1] + '" viewBox="0 0 12 12" role="img" aria-label="' + (label || s[2]) + '">' + SHAPES[s[0]] + "</svg>";
  }
  window.HERALD = { icon: icon, mark: mark, STATUS: STATUS };

  function hydrate(scope) {
    scope.querySelectorAll("[data-i]").forEach(function (el) {
      el.outerHTML = icon(el.getAttribute("data-i"), el.getAttribute("data-cls"));
    });
    scope.querySelectorAll("[data-s]").forEach(function (el) {
      var key = el.getAttribute("data-s");
      var s = STATUS[key] || STATUS.neutral;
      el.classList.add("st", "t-" + s[1]);
      var onlyMark = el.hasAttribute("data-mark-only");
      var label = el.textContent.trim() || s[2];
      el.innerHTML = mark(key, label) + (onlyMark ? "" : '<span class="st-label">' + label + "</span>");
      el.removeAttribute("data-s");
    });
    scope.querySelectorAll("[data-copy]").forEach(function (el) {
      if (el.tagName !== "BUTTON") return;
      el.classList.add("copy");
      el.setAttribute("aria-label", el.getAttribute("aria-label") || "Copy");
      el.innerHTML = icon("copy", "cp") + icon("check", "ok");
    });
  }

  /* ---------- Sidebar ---------- */
  var NAV = [
    { items: [["overview", "Overview", "layout-dashboard", "overview.html", "G O"]] },
    { label: "Mail", items: [
      ["emails", "Emails", "send", "emails.html", "G E"],
      ["inbound", "Inbound", "inbox", "inbound.html", "G I", { count: "2", s: "failed", title: "2 failed" }],
      ["routes", "Routes", "route", "index.html#not-mocked"],
      ["templates", "Templates", "file-code", "index.html#not-mocked", "G T"],
      ["sandbox", "Sandbox", "flask-conical", "index.html#not-mocked"]
    ] },
    { label: "Audience", items: [
      ["contacts", "Contacts", "users", "index.html#not-mocked", "G C"],
      ["segments", "Segments & topics", "list-filter", "index.html#not-mocked"],
      ["broadcasts", "Broadcasts", "megaphone", "broadcast.html", "G B"],
      ["triggers", "Triggers", "zap", "index.html#not-mocked"]
    ] },
    { label: "Deliverability", items: [
      ["domains", "Domains", "globe", "domains.html", "G D"],
      ["providers", "Providers", "plug", "index.html#not-mocked"],
      ["suppressions", "Suppressions", "ban", "index.html#not-mocked", "G S"],
      ["analytics", "Analytics", "chart-column", "index.html#not-mocked"]
    ] },
    { label: "Developers", items: [
      ["keys", "API keys", "key-round", "index.html#not-mocked", "G K"],
      ["webhooks", "Webhooks", "webhook", "webhooks.html", "G W", { count: "1", s: "failing", title: "1 endpoint failing" }],
      ["events", "Event log", "activity", "index.html#not-mocked", "G L"]
    ] }
  ];
  var GO = {};
  NAV.forEach(function (g) { g.items.forEach(function (it) { if (it[4]) GO[it[4].slice(-1).toLowerCase()] = it[3]; }); });

  function navItem(it, page) {
    var extra = it[5];
    var count = extra ? '<span class="count" title="' + (extra.title || "") + '">' + mark(extra.s, extra.title) + extra.count + "</span>" : "";
    var hint = it[4] ? '<span class="hint">' + it[4].split(" ").map(function (k) { return '<span class="kbd">' + k + "</span>"; }).join(" ") + "</span>" : "";
    return '<a class="nav-item" href="' + it[3] + '"' + (it[0] === page ? ' aria-current="page"' : "") + ">" +
      icon(it[2]) + "<span>" + it[1] + "</span>" + count + hint + "</a>";
  }

  function renderSidebar(page) {
    var el = document.getElementById("sidebar");
    if (!el) return;
    var groups = NAV.map(function (g) {
      return '<div class="nav-group">' + (g.label ? '<div class="nav-label">' + g.label + "</div>" : "") +
        g.items.map(function (it) { return navItem(it, page); }).join("") + "</div>";
    }).join("");
    el.setAttribute("aria-label", "Primary");
    el.innerHTML =
      '<div class="proj" role="button" tabindex="0" aria-label="Switch project">' +
        '<span class="blazon" data-blazon="Acme Billing" aria-hidden="true"></span>' +
        '<div class="trunc"><div class="proj-name trunc">Acme Billing</div><div class="proj-sub">Live &middot; 3 domains</div></div>' +
        icon("chevrons-up-down") +
      "</div>" +
      '<button class="jump" type="button" data-open-palette>' + icon("search") + '<span class="lbl">Search or jump to</span>' +
        '<span class="kbd">Ctrl K</span></button>' +
      '<div class="nav">' + groups + "</div>" +
      '<div class="side-foot">' +
        '<a class="health" href="index.html#not-mocked" title="Instance health">' + mark("healthy") + "<span>Workers healthy</span><span class=\"v\"><i class=\"herald-glyph\" aria-hidden=\"true\"></i>v0.3.0</span></a>" +
        '<div class="me"><span class="avatar">SO</span><span>Sam Ortiz</span><span class="role">Owner</span>' +
          '<a class="btn btn-ghost btn-sm btn-icon" href="index.html#not-mocked" aria-label="Settings" title="Settings (G ,)">' + icon("settings", "i-sm") + "</a></div>" +
      "</div>";
  }

  /* ---------- Topbar ---------- */
  function renderTopbar() {
    var el = document.getElementById("topbar");
    if (!el) return;
    var crumbs = (document.body.getAttribute("data-crumbs") || "").split("|").filter(Boolean);
    var html = crumbs.map(function (c, i) {
      var parts = c.split(">");
      var last = i === crumbs.length - 1;
      var cls = i < crumbs.length - 1 ? ' class="hide-sm"' : "";
      var sep = i ? '<span class="sep' + (i < crumbs.length - 1 ? " hide-sm" : "") + '">/</span>' : "";
      var mono = parts[0].indexOf("_") > 1 ? ' class="mono"' : "";
      return sep + (last ? '<span aria-current="page"' + mono + ">" + parts[0] + "</span>" : '<a href="' + parts[1] + '"' + cls + ">" + parts[0] + "</a>");
    }).join("");
    var test = params.get("mode") === "test";
    el.innerHTML =
      '<button class="btn btn-ghost btn-icon menu-btn" type="button" aria-label="Open navigation">' + icon("menu") + "</button>" +
      '<nav class="crumbs" aria-label="Breadcrumb">' + html + "</nav>" +
      '<div class="topbar-actions">' +
        '<div class="seg" role="group" aria-label="Data mode"><button type="button" aria-pressed="' + !test + '">Live</button><button type="button" aria-pressed="' + test + '">Test</button></div>' +
        '<button class="btn btn-ghost btn-icon hide-sm" type="button" aria-label="Keyboard shortcuts" title="Keyboard shortcuts (?)">' + icon("keyboard") + "</button>" +
        '<button class="btn btn-ghost btn-icon" type="button" data-theme-toggle aria-label="Toggle theme" title="Toggle theme">' + icon("sun", "i-light") + icon("moon", "i-dark") + "</button>" +
      "</div>";
    if (test) el.insertAdjacentHTML("afterend", '<div class="test-band" aria-hidden="true"></div>');
  }

  /* ---------- Command palette ---------- */
  var PALETTE =
    '<div class="overlay" id="palette" hidden><div class="palette" role="dialog" aria-modal="true" aria-label="Search or jump to">' +
      '<div class="palette-input">' + icon("search", "i-lg") + '<span class="q">jordan.lee@<span class="caret"></span></span><span class="kbd">Esc</span></div>' +
      '<div class="palette-body" role="listbox">' +
        '<div class="palette-group">Emails to this address</div>' +
        '<a class="palette-item" href="email.html" aria-selected="true">' + mark("bounced") + '<span class="trunc">Your invoice INV-2026-0142 is ready</span><span class="s"><mark>jordan.lee@</mark>example.com &middot; 2 h ago</span></a>' +
        '<a class="palette-item" href="email.html">' + mark("delivered") + '<span class="trunc">Payment received for INV-2026-0118</span><span class="s"><mark>jordan.lee@</mark>example.com &middot; Nov 28</span></a>' +
        '<a class="palette-item" href="email.html">' + mark("delivered") + '<span class="trunc">Welcome to Acme Billing</span><span class="s"><mark>jordan.lee@</mark>example.com &middot; Oct 3</span></a>' +
        '<div class="palette-group">Suppressions</div>' +
        '<a class="palette-item" href="index.html#not-mocked">' + mark("suppressed") + '<span><mark>jordan.lee@</mark>example.com</span><span class="s">Hard bounce &middot; added 2 h ago by em_2xK9fQ7mRw4k</span></a>' +
        '<div class="palette-group">Contacts</div>' +
        '<a class="palette-item" href="index.html#not-mocked">' + icon("user-round") + '<span>Jordan Lee &middot; <mark>jordan.lee@</mark>example.com</span><span class="s">Newsletter, Product updates</span></a>' +
        '<div class="palette-group">Actions</div>' +
        '<a class="palette-item" href="index.html#not-mocked">' + icon("ban") + '<span>Remove <mark>jordan.lee@</mark>example.com from suppressions</span><span class="s">Requires admin</span></a>' +
        '<a class="palette-item" href="emails.html">' + icon("send") + '<span>Show all emails to <mark>jordan.lee@</mark>example.com</span><span class="s"><span class="kbd">G</span> <span class="kbd">E</span></span></a>' +
      "</div>" +
      '<div class="palette-foot"><span><span class="kbd">&uarr;</span><span class="kbd">&darr;</span> Move</span><span><span class="kbd">Enter</span> Open</span><span>Paste any <code class="mono">em_</code>, <code class="mono">in_</code> or <code class="mono">evt_</code> id to jump straight to it</span></div>' +
    "</div></div>";

  function openPalette() { var p = document.getElementById("palette"); if (p) p.hidden = false; }
  function closePalette() { var p = document.getElementById("palette"); if (p) p.hidden = true; }

  /* ---------- Tabs ---------- */
  function initTabs() {
    document.querySelectorAll('[role="tablist"]').forEach(function (list) {
      var tabs = list.querySelectorAll('[role="tab"]');
      function select(tab) {
        tabs.forEach(function (t) {
          var on = t === tab;
          t.setAttribute("aria-selected", on);
          var panel = document.getElementById(t.getAttribute("aria-controls"));
          if (panel) panel.hidden = !on;
        });
      }
      tabs.forEach(function (t) { t.addEventListener("click", function () { select(t); }); });
      var want = params.get("tab");
      var initial = want && list.querySelector('[data-tab="' + want + '"]');
      select(initial || list.querySelector('[aria-selected="true"]') || tabs[0]);
    });
  }

  /* ---------- Keyboard ---------- */
  var pendingG = false;
  function onKey(e) {
    var typing = /INPUT|TEXTAREA|SELECT/.test(e.target.tagName) || e.target.isContentEditable;
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") { e.preventDefault(); openPalette(); return; }
    if (e.key === "Escape") { closePalette(); return; }
    if (typing) return;
    if (pendingG) { pendingG = false; var dest = GO[e.key.toLowerCase()]; if (dest) location.href = dest; return; }
    if (e.key === "g") { pendingG = true; setTimeout(function () { pendingG = false; }, 900); return; }
    var table = document.querySelector("table[data-nav]");
    if (table && (e.key === "j" || e.key === "k" || e.key === "Enter")) {
      var rows = Array.prototype.slice.call(table.querySelectorAll("tbody tr"));
      var cur = rows.findIndex(function (r) { return r.getAttribute("aria-selected") === "true"; });
      if (e.key === "Enter" && cur >= 0) { var href = rows[cur].getAttribute("data-href"); if (href) location.href = href; return; }
      var next = e.key === "j" ? Math.min(rows.length - 1, cur + 1) : Math.max(0, cur - 1);
      rows.forEach(function (r, i) { r.setAttribute("aria-selected", i === next); });
      rows[next].scrollIntoView({ block: "nearest" });
    }
  }

  /* ---------- Boot ---------- */
  function boot() {
    var page = document.body.getAttribute("data-page");
    renderSidebar(page);
    renderTopbar();
    document.body.insertAdjacentHTML("beforeend", PALETTE);
    hydrate(document);
    initTabs();
    var style = document.createElement("style");
    style.textContent = ':root[data-theme="dark"] .i-light, :root[data-theme="light"] .i-dark { display: none; }';
    document.head.appendChild(style);
    document.addEventListener("click", function (e) {
      var t = e.target.closest("[data-theme-toggle]");
      if (t) { toggleTheme(); return; }
      if (e.target.closest("[data-open-palette]")) { openPalette(); return; }
      if (e.target.id === "palette") { closePalette(); return; }
      var c = e.target.closest("button[data-copy]");
      if (c) {
        try { navigator.clipboard.writeText(c.getAttribute("data-copy")); } catch (err) { /* file:// may block clipboard */ }
        c.classList.add("copied");
        setTimeout(function () { c.classList.remove("copied"); }, 1400);
        return;
      }
      var row = e.target.closest("tr[data-href]");
      if (row) location.href = row.getAttribute("data-href");
    });
    document.addEventListener("keydown", onKey);
    if (params.get("palette") === "1") openPalette();
    document.dispatchEvent(new Event("herald:ready"));
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", boot);
  else boot();
})();
