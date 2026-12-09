// Follows the visitor's system theme (or ?theme=light|dark) before first paint.
(function () {
  var q = new URLSearchParams(location.search).get("theme");
  var dark = q ? q === "dark" : matchMedia("(prefers-color-scheme: dark)").matches;
  document.documentElement.setAttribute("data-theme", dark ? "dark" : "light");
})();
