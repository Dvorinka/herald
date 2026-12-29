import { useAnimationFrame, animate, useReducedMotion } from "motion/react";
import { useCallback, useEffect, useRef } from "react";

import { sampleAt, threshold } from "@/lib/cells";
import type { Tincture } from "@/lib/status";
import { useTheme } from "@/lib/theme";

export interface TerrainLayer {
  tincture: Tincture;
  values: readonly number[];
}

interface Props {
  values: readonly number[];
  max: number;
  /** What went wrong, hanging below the ground line on its own scale. */
  below?: { layers: readonly TerrainLayer[]; max: number; rows: number };
  cell?: number;
  /** Sound keeps travelling through the terrain. Off for reduced motion and off screen. */
  live?: boolean;
  active?: number | null;
  onActive?: (index: number | null) => void;
  className?: string;
}

/**
 * The data drawn as the call: volume as a landscape of dither cells, bright at
 * the surface and thinning towards the ground. Decorative to assistive tech;
 * the caller names it and offers the same numbers as text.
 */
export function Terrain({ values, max, below, cell = 5, live = false, active = null, onActive, className = "" }: Props) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const st = useRef({ phase: 0, reveal: 0, visible: true, last: 0 });
  const reduce = useReducedMotion();
  const { resolved } = useTheme();
  const n = values.length;

  const paint = useCallback(() => {
    const el = canvas.current;
    const ctx = el?.getContext("2d");
    if (!el || !ctx || n === 0) return;
    const w = el.clientWidth, h = el.clientHeight;
    const dpr = Math.min(2, window.devicePixelRatio || 1);
    if (el.width !== Math.round(w * dpr) || el.height !== Math.round(h * dpr)) {
      el.width = Math.round(w * dpr);
      el.height = Math.round(h * dpr);
    }
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    const css = getComputedStyle(el);
    const cols = Math.floor(w / cell);
    const under = below ? below.rows + 2 : 0;
    const rows = Math.max(1, Math.floor(h / cell) - under);
    const ground = rows * cell;
    const dot = cell - 1;
    const { phase, reveal } = st.current;
    const bucketOf = (x: number) => Math.min(n - 1, Math.floor((x / cols) * n));
    ctx.fillStyle = css.color;
    for (let x = 0; x < cols; x++) {
      const at = (x + 0.5) / cols;
      const rise = Math.max(0, Math.min(1, reveal * 1.6 - at * 0.6));
      const v = max > 0 ? sampleAt(values, at * n - 0.5) / max : 0;
      const top = v * rows * rise;
      const lit = active !== null && bucketOf(x) === active;
      const dim = active !== null && !lit;
      for (let y = 0; y < top; y++) {
        const depth = top - y;
        const wave = live ? 0.2 * Math.sin((x * 0.16 - y * 0.05) - phase) : 0;
        const tone = depth <= 1 ? 1 : lit ? 0.95 : 0.2 + 0.55 * (y / Math.max(1, top)) + wave;
        if (depth > 1 && tone < threshold(x, y)) continue;
        ctx.globalAlpha = dim ? 0.35 : 1;
        ctx.fillRect(x * cell, ground - (y + 1) * cell, dot, dot);
      }
    }
    ctx.globalAlpha = 0.4;
    for (let x = 0; x < cols; x += 2) ctx.fillRect(x * cell, ground + 2, dot, 1);
    if (below) {
      for (let i = 0; i < n; i++) {
        const x0 = Math.ceil((i / n) * cols), x1 = Math.max(x0 + 1, Math.floor(((i + 1) / n) * cols) - (cols / n > 4 ? 1 : 0));
        let y = 0;
        for (const layer of below.layers) {
          const v = layer.values[i] ?? 0;
          if (v <= 0) continue;
          const tall = Math.max(1, Math.round((v / below.max) * below.rows * Math.min(1, reveal * 1.3)));
          ctx.fillStyle = css.getPropertyValue(`--${layer.tincture === "sable" ? "fg-muted" : layer.tincture}`).trim();
          ctx.globalAlpha = active === null || active === i ? 1 : 0.3;
          for (let k = 0; k < tall && y < below.rows; k++, y++) {
            for (let x = x0; x < x1; x++) ctx.fillRect(x * cell, ground + (y + 1) * cell + 2, dot, dot);
          }
        }
      }
    }
    ctx.globalAlpha = 1;
    // `resolved` is read through getComputedStyle, so a theme change must repaint.
    // oxlint-disable-next-line react/memo-dependencies, react-hooks/exhaustive-deps
  }, [values, max, below, cell, live, active, n, resolved]);

  const latest = useRef(paint);
  useEffect(() => {
    latest.current = paint;
    paint();
  }, [paint]);

  useEffect(() => {
    const el = canvas.current;
    if (!el) return;
    const ro = new ResizeObserver(() => latest.current());
    ro.observe(el);
    const io = new IntersectionObserver(([e]) => {
      st.current.visible = e?.isIntersecting ?? true;
    });
    io.observe(el);
    return () => {
      ro.disconnect();
      io.disconnect();
    };
  }, []);

  useEffect(() => {
    if (reduce) {
      st.current.reveal = 1;
      latest.current();
      return;
    }
    const a = animate(st.current.reveal, 1, {
      duration: 0.9,
      ease: [0.2, 0, 0, 1],
      onUpdate: (v) => {
        st.current.reveal = v;
        latest.current();
      },
    });
    return () => a.stop();
  }, [reduce]);

  // About 20 frames a second is enough for sound drifting through cells.
  useAnimationFrame((time, delta) => {
    if (!live || reduce || !st.current.visible || document.hidden) return;
    st.current.phase += delta * 0.0016;
    if (time - st.current.last < 48) return;
    st.current.last = time;
    latest.current();
  });

  return (
    <canvas
      ref={canvas}
      className={`terrain ${className}`}
      aria-hidden="true"
      onPointerMove={onActive && ((e) => {
        const r = e.currentTarget.getBoundingClientRect();
        onActive(Math.max(0, Math.min(n - 1, Math.floor(((e.clientX - r.left) / r.width) * n))));
      })}
      onPointerLeave={onActive && (() => onActive(null))}
    />
  );
}
