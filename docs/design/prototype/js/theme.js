// Runs in <head>, before first paint, so a page never flashes or animates between themes.
(function () {
  var t = new URLSearchParams(location.search).get("theme");
  if (t !== "dark" && t !== "light") {
    try { t = localStorage.getItem("herald-theme"); } catch (e) { t = null; }
  }
  if (t !== "dark" && t !== "light") t = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  document.documentElement.setAttribute("data-theme", t);
})();
