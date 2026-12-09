import { useAnimationFrame, animate, useReducedMotion } from "motion/react";
import { useCallback, useEffect, useRef, type RefObject } from "react";

import { buildCallField, paintCall, type CallField } from "@/lib/dither";
import { useTheme } from "@/lib/theme";

function rgba(el: Element): number {
  const c = document.createElement("canvas").getContext("2d");
  if (!c) return 0xffffffff;
  c.fillStyle = getComputedStyle(el).color;
  c.fillRect(0, 0, 1, 1);
  const [r = 255, g = 255, b = 255, a = 255] = c.getImageData(0, 0, 1, 1).data;
  return ((a << 24) | (b << 16) | (g << 8) | r) >>> 0; // little-endian RGBA
}

interface Props {
  /** The glyph the call comes out of; its bell sets the origin. */
  bell: RefObject<Element | null>;
  /** proclaim: travels out once, then settles. listen: keeps travelling. still: drawn once. */
  mode: "proclaim" | "listen" | "still";
  wave?: number;
  spread?: number;
  clear?: number;
  className?: string;
  /** Listen mode: called each time a new wavefront leaves the bell. */
  onWave?: () => void;
  /** Listen mode: bump it to sound the call on demand; one wavelength rushes out. */
  kick?: number;
}

/**
 * The call (system.md section 5): an ordered dither radiating from the bell of
 * the mark. Decorative, so aria-hidden. Only the overview hero and the
 * onboarding rail use it.
 */
export function Call({ bell, mode, wave = 30, spread = 0.5, clear = 24, className = "", onWave, kick = 0 }: Props) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const st = useRef<{ f: CallField; img: ImageData; buf: Uint32Array; colour: number; w: number } | null>(null);
  const anim = useRef({ phase: 0, reveal: mode === "proclaim" ? 0 : 1, visible: true });
  const reduce = useReducedMotion();
  const { resolved } = useTheme();
  const waveCb = useRef(onWave);
  useEffect(() => {
    waveCb.current = onWave;
  });
  // A kick adds one wavelength still to travel, spent fast over the next frames.
  const rush = useRef(0);
  const kicked = useRef(kick);
  useEffect(() => {
    if (kick === kicked.current) return;
    kicked.current = kick;
    rush.current += wave;
  }, [kick, wave]);

  // Reads refs only, so it never changes identity.
  const paint = useCallback(() => {
    const s = st.current;
    const ctx = canvas.current?.getContext("2d");
    if (!s || !ctx) return;
    paintCall(s.f, s.buf, s.w, s.colour, anim.current.phase, anim.current.reveal);
    ctx.putImageData(s.img, 0, 0);
  }, []);

  // Build the field for the current size, bell position and theme.
  useEffect(() => {
    const el = canvas.current;
    if (!el) return;
    const build = () => {
      const w = Math.round(el.clientWidth);
      const h = Math.round(el.clientHeight);
      const g = bell.current;
      if (!w || !h || !g) return;
      const cr = el.getBoundingClientRect();
      const gr = g.getBoundingClientRect();
      // The bell mouth sits at 83% / 41% of the 512 x 512 glyph box.
      const ox = gr.left - cr.left + gr.width * 0.83;
      const oy = gr.top - cr.top + gr.height * 0.41;
      el.width = w;
      el.height = h;
      const ctx = el.getContext("2d");
      if (!ctx) return;
      const img = ctx.createImageData(w, h);
      st.current = { f: buildCallField(w, h, { ox, oy, wave, spread, clear }), img, buf: new Uint32Array(img.data.buffer), colour: rgba(el), w };
      paint();
    };
    build();
    const ro = new ResizeObserver(build);
    ro.observe(el);
    return () => ro.disconnect();
    // `resolved` is read through getComputedStyle (rgba), so a theme change must rebuild.
    // oxlint-disable-next-line react/exhaustive-effect-dependencies
  }, [bell, wave, spread, clear, resolved, paint]);

  // Pause when off screen.
  useEffect(() => {
    const el = canvas.current;
    if (!el) return;
    const io = new IntersectionObserver(([e]) => {
      anim.current.visible = e?.isIntersecting ?? true;
    });
    io.observe(el);
    return () => io.disconnect();
  }, []);

  // Proclaim: the sound travels out once over 1.6 s.
  useEffect(() => {
    if (mode !== "proclaim" || reduce) {
      anim.current.reveal = 1;
      paint();
      return;
    }
    const a = animate(0, 1, {
      duration: 1.6,
      ease: [0.2, 0, 0, 1],
      onUpdate: (v) => {
        anim.current.reveal = v;
        anim.current.phase = (1 - v) * -wave;
        paint();
      },
    });
    return () => a.stop();
  }, [mode, reduce, wave, paint]);

  // Listen: one wavefront every 2.4 s while visible. During a kick's rush the
  // wavefronts are the kicker's own, so they don't count as waves.
  useAnimationFrame((_t, delta) => {
    if (mode !== "listen" || reduce || !anim.current.visible || document.hidden) return;
    const extra = rush.current > 0 ? Math.min(rush.current, (delta / 360) * wave) : 0;
    rush.current -= extra;
    const next = anim.current.phase + (delta / 2400) * wave + extra;
    anim.current.phase = next % wave;
    paint();
    if (next >= wave && extra === 0) waveCb.current?.();
  });

  return <canvas ref={canvas} className={`call ${className}`} aria-hidden="true" data-testid="call" />;
}
