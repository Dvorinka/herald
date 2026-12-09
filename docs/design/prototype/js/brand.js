/*
 * herald brand devices for the prototype: the dithered "call" (the sound of
 * the trumpet, printed like a halftone), dithered areas and glows.
 * Ordered (Bayer 8x8) dithering on <canvas>, drawn in the element's CSS
 * `color`, so every field follows the theme. Static: nothing animates.
 *
 *   <canvas class="dither" data-field="call" data-origin="0.18,0.62"></canvas>
 *   <canvas class="dither" data-field="area" data-values="3,5,9,..."></canvas>
 *   <canvas class="dither" data-field="glow"></canvas>
 */
(function () {
  "use strict";
  var B = [0, 32, 8, 40, 2, 34, 10, 42, 48, 16, 56, 24, 50, 18, 58, 26, 12, 44, 4, 36, 14, 46, 6, 38, 60, 28, 52, 20, 62, 30, 54, 22, 3, 35, 11, 43, 1, 33, 9, 41, 51, 19, 59, 27, 49, 17, 57, 25, 15, 47, 7, 39, 13, 45, 5, 37, 63, 31, 55, 23, 61, 29, 53, 21];
  function clamp(v) { return v < 0 ? 0 : v > 1 ? 1 : v; }
  function smooth(a, b, v) { var t = clamp((v - a) / (b - a)); return t * t * (3 - 2 * t); }
  function hash(x, y) { var h = Math.sin(x * 127.1 + y * 311.7) * 43758.5453; return h - Math.floor(h); }

  var FIELDS = {
    // Concentric wavefronts leaving the trumpet's bell, inside a cone, fading with distance.
    call: function (el, w, h) {
      var o = (el.getAttribute("data-origin") || "0.2,0.6").split(",").map(Number);
      var ox = o[0] * w, oy = o[1] * h;
      // If the trumpet glyph sits on the field, the call starts at its bell
      // (the bell mouth is at 82% / 41% of the 512 x 512 glyph box).
      var glyph = el.parentElement && el.parentElement.querySelector("[data-bell]");
      if (glyph) {
        var cr = el.getBoundingClientRect(), gr = glyph.getBoundingClientRect();
        ox = gr.left - cr.left + gr.width * 0.83; oy = gr.top - cr.top + gr.height * 0.41;
      }
      var dir = (+el.getAttribute("data-dir") || -9) * Math.PI / 180;   // the mark's -9 degree pose
      var spread = +el.getAttribute("data-spread") || 0.62;
      var lambda = +el.getAttribute("data-wave") || 46;
      var reach = (+el.getAttribute("data-reach") || 1.15) * Math.max(w - ox, 160);
      var clear = +el.getAttribute("data-clear") || 24;
      return function (x, y) {
        var dx = x - ox, dy = y - oy, r = Math.hypot(dx, dy);
        if (dx < -6) return 0;                       // nothing behind the bell
        var a = Math.atan2(dy, dx) - dir;
        a = Math.atan2(Math.sin(a), Math.cos(a));
        var cone = Math.exp(-Math.pow(a / spread, 2));
        var ring = Math.pow(0.5 + 0.5 * Math.cos(2 * Math.PI * (r - clear) / lambda), 3.2);
        var fall = Math.pow(clamp(1 - r / reach), 1.05);
        var glow = 0.3 * Math.pow(clamp(1 - r / (reach * 0.7)), 2);
        var near = smooth(clear * 0.6, clear * 1.4, r);
        return clamp((ring + glow) * cone * fall * near * 1.55);
      };
    },
    // A filled area under a series, dense at the line, thinning towards the baseline.
    area: function (el, w, h) {
      var v = (el.getAttribute("data-values") || "").split(",").map(Number);
      var max = +el.getAttribute("data-max") || Math.max.apply(null, v) * 1.12 || 1;
      return function (x, y) {
        var p = x / w * (v.length - 1), i = Math.floor(p), f = p - i;
        var val = v[i] + ((v[i + 1] === undefined ? v[i] : v[i + 1]) - v[i]) * f;
        var top = h - (val / max) * h;
        if (y < top - 1) return 0;
        if (y < top + 1.5) return 1;
        return clamp(0.08 + 0.72 * Math.pow(1 - (y - top) / (h - top + 1), 1.6));
      };
    },
    // Soft radial pool, for empty states.
    glow: function (el, w, h) {
      return function (x, y) {
        var r = Math.hypot((x - w / 2) / (w / 2), (y - h * 0.62) / (h * 0.62));
        return clamp(Math.pow(1 - r, 1.8) * 0.9);
      };
    }
  };

  function draw(el) {
    var field = FIELDS[el.getAttribute("data-field")];
    if (!field) return;
    var w = el.clientWidth, h = el.clientHeight;
    if (!w || !h) return;
    var dpr = window.devicePixelRatio || 1;
    var cell = +el.getAttribute("data-cell") || 3;      // CSS px per dither cell
    el.width = Math.round(w * dpr); el.height = Math.round(h * dpr);
    var ctx = el.getContext("2d");
    ctx.clearRect(0, 0, el.width, el.height);
    ctx.fillStyle = getComputedStyle(el).color;
    var f = field(el, w, h), dot = Math.max(1, (cell - 1) * dpr), cols = Math.ceil(w / cell), rows = Math.ceil(h / cell);
    for (var j = 0; j < rows; j++) {
      for (var i = 0; i < cols; i++) {
        var t = f(i * cell + cell / 2, j * cell + cell / 2);
        if (t > (B[(j & 7) * 8 + (i & 7)] + 0.5) / 64) ctx.fillRect(i * cell * dpr, j * cell * dpr, dot, dot);
      }
    }
  }

  /* Tick gauge: a half circle of ticks; filled ticks take the element's tincture,
     the alert threshold is a longer ink tick. <div class="gauge t-or" data-value="1.1" data-max="4" data-threshold="2"> */
  function gauge(el) {
    if (el.querySelector("svg")) return;
    var v = +el.getAttribute("data-value"), max = +el.getAttribute("data-max"), th = +el.getAttribute("data-threshold");
    var n = 44, cx = 130, cy = 122, r1 = 92, r2 = 116, out = "";
    for (var k = 0; k < n; k++) {
      var f = k / (n - 1), a = Math.PI * (1 - f);
      var on = f <= v / max + 1e-9;
      var c = Math.cos(a), s = Math.sin(a);
      out += '<line x1="' + (cx + c * r1).toFixed(1) + '" y1="' + (cy - s * r1).toFixed(1) + '" x2="' + (cx + c * r2).toFixed(1) + '" y2="' + (cy - s * r2).toFixed(1) + '" stroke="' + (on ? "currentColor" : "var(--bg-selected)") + '" stroke-width="3" stroke-linecap="round"/>';
    }
    if (th) {
      var ta = Math.PI * (1 - th / max), tc = Math.cos(ta), ts = Math.sin(ta);
      out += '<line x1="' + (cx + tc * (r1 - 10)).toFixed(1) + '" y1="' + (cy - ts * (r1 - 10)).toFixed(1) + '" x2="' + (cx + tc * (r2 + 6)).toFixed(1) + '" y2="' + (cy - ts * (r2 + 6)).toFixed(1) + '" stroke="var(--fg)" stroke-width="2" stroke-linecap="round"/>';
    }
    el.insertAdjacentHTML("afterbegin", '<svg viewBox="0 0 260 130" aria-hidden="true">' + out + "</svg>");
  }

  /* Seal: a ring split into one segment per required item. Done segments are
     hatched in the element's tincture, missing ones are a dashed outline.
     <div class="seal t-vert" data-of="5" data-done="4"> */
  var sealN = 0;
  function seal(el) {
    if (el.querySelector("svg")) return;
    var of = +el.getAttribute("data-of"), done = +el.getAttribute("data-done");
    var c = 110, R = 104, r = 78, gap = 4, id = "seal-h" + (++sealN), out = "";
    function pt(rad, deg) { var a = (deg - 90) * Math.PI / 180; return (c + rad * Math.cos(a)).toFixed(2) + " " + (c + rad * Math.sin(a)).toFixed(2); }
    for (var k = 0; k < of; k++) {
      var a0 = k * 360 / of + gap / 2, a1 = (k + 1) * 360 / of - gap / 2, big = a1 - a0 > 180 ? 1 : 0;
      var d = "M" + pt(R, a0) + " A" + R + " " + R + " 0 " + big + " 1 " + pt(R, a1) + " L" + pt(r, a1) + " A" + r + " " + r + " 0 " + big + " 0 " + pt(r, a0) + " Z";
      out += k < done
        ? '<path d="' + d + '" style="fill: color-mix(in oklab, currentColor 20%, var(--bg))"/><path d="' + d + '" fill="url(#' + id + ')"/>'
        : '<path d="' + d + '" fill="none" stroke="var(--border-strong)" stroke-width="1.5" stroke-dasharray="4 4"/>';
    }
    var pat = '<defs><pattern id="' + id + '" width="5" height="5" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><rect width="1.6" height="5" fill="currentColor"/></pattern></defs>';
    el.insertAdjacentHTML("afterbegin", '<svg viewBox="0 0 220 220" aria-hidden="true">' + pat + out + "</svg>");
  }

  /* Blazon: a project's coat of arms, generated from its name. Ink and paper
     only (tinctures are reserved for status). A heater shield, one division,
     and the ink half optionally crosshatched. <span class="blazon" data-blazon="Acme Billing"> */
  var DIV = [
    "M12 0H24V30H12Z",                                   // per pale
    "M0 15H24V30H0Z",                                    // per fess
    "M0 0H24V30Z",                                       // per bend
    "M0 0H12V14H0ZM12 14H24V30H12Z",                     // quarterly
    "M0 30V22L12 10L24 22V30Z",                          // per chevron
    "M0 0H24V10H0Z",                                     // chief
    "M8.5 0H15.5V30H8.5Z",                               // pale
    "M0 0L12 15L0 30ZM24 0L12 15L24 30Z",                // per saltire
    "M9.5 0H14.5V30H9.5ZM0 9H24V14H0Z",                  // cross
    "M-3 3L3 -3L27 27L21 33Z"                            // bend
  ];
  var blN = 0;
  function blazon(el) {
    if (el.querySelector("svg")) return;
    var name = el.getAttribute("data-blazon") || "", h = 0;
    h = 2166136261;
    for (var k = 0; k < name.length; k++) h = Math.imul(h ^ name.charCodeAt(k), 16777619) >>> 0;
    h = Math.imul(h ^ (h >>> 15), 2246822507) >>> 0; h = (h ^ (h >>> 13)) >>> 0;
    var id = "bl" + (++blN), shield = "M1.5 1.5H22.5V13C22.5 21 17 26 12 28.5C7 26 1.5 21 1.5 13Z";
    var hatched = (h >>> 8) % 3 === 0;
    el.innerHTML = '<svg viewBox="0 0 24 30"><defs><clipPath id="' + id + '"><path d="' + shield + '"/></clipPath>' +
      (hatched ? '<pattern id="' + id + 'p" width="3" height="3" patternUnits="userSpaceOnUse"><path d="M0 .5H3M.5 0V3" stroke="currentColor" stroke-width=".7"/></pattern>' : "") +
      '</defs><path d="' + shield + '" fill="var(--bg)"/><g clip-path="url(#' + id + ')"><path d="' + DIV[h % DIV.length] + '" fill="' + (hatched ? "url(#" + id + "p)" : "currentColor") + '"/></g>' +
      '<path d="' + shield + '" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round"/></svg>';
  }

  function drawAll() {
    document.querySelectorAll(".blazon[data-blazon]").forEach(blazon);
    document.querySelectorAll("canvas.dither").forEach(draw);
    document.querySelectorAll(".gauge[data-value]").forEach(gauge);
    document.querySelectorAll(".seal[data-of]").forEach(seal);
  }
  window.HERALD_DITHER = { draw: draw, drawAll: drawAll };
  document.addEventListener("herald:ready", drawAll);
  if (document.readyState !== "loading") setTimeout(drawAll, 0); else document.addEventListener("DOMContentLoaded", drawAll);
  new MutationObserver(drawAll).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
  var t; window.addEventListener("resize", function () { clearTimeout(t); t = setTimeout(drawAll, 120); });
})();
