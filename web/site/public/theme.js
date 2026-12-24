// Follows ?theme=, the visitor's saved choice or the system theme before first paint.
(function () {
  var q = new URLSearchParams(location.search).get("theme");
  var saved = null;
  try {
    saved = localStorage.getItem("herald.theme");
  } catch {
    // storage blocked: fall back to the system theme
  }
  var dark = q
    ? q === "dark"
    : saved === "dark" || saved === "light"
      ? saved === "dark"
      : matchMedia("(prefers-color-scheme: dark)").matches;
  document.documentElement.setAttribute("data-theme", dark ? "dark" : "light");
})();
