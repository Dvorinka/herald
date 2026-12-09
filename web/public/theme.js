// Applies the saved theme before first paint so nothing flashes or animates.
// Classic blocking script (no inline JS, CSP-friendly). Mirrors src/lib/theme.ts.
(function () {
  var pref = "system";
  try { pref = localStorage.getItem("herald.theme") || "system"; } catch {}
  var q = new URLSearchParams(location.search).get("theme");
  if (q === "light" || q === "dark") pref = q;
  var dark = pref === "dark" || (pref === "system" && matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.setAttribute("data-theme", dark ? "dark" : "light");
})();
