// Applies the saved theme, density and language before first paint so
// nothing flashes or animates. Classic blocking script (no inline JS,
// CSP-friendly). Mirrors src/lib/theme.ts and src/lib/i18n.ts.
(function () {
  var pref = "system";
  try { pref = localStorage.getItem("herald.theme") || "system"; } catch {}
  var q = new URLSearchParams(location.search).get("theme");
  if (q === "light" || q === "dark") pref = q;
  var dark = pref === "dark" || (pref === "system" && matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.setAttribute("data-theme", dark ? "dark" : "light");
  var density = "comfortable";
  try { density = localStorage.getItem("herald.density") || "comfortable"; } catch {}
  if (density !== "compact") density = "comfortable";
  document.documentElement.setAttribute("data-density", density);
  var lang = null;
  try { lang = localStorage.getItem("herald.locale"); } catch {}
  var ql = new URLSearchParams(location.search).get("lang");
  if (ql === "en" || ql === "cs") lang = ql;
  if (lang !== "en" && lang !== "cs") lang = navigator.language && navigator.language.toLowerCase().indexOf("cs") === 0 ? "cs" : "en";
  document.documentElement.setAttribute("lang", lang);
})();
