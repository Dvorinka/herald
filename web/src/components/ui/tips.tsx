import { useEffect, useState } from "react";

interface Tip {
  text: string;
  x: number;
  y: number;
  below: boolean;
}

/**
 * Turns every `title` into herald's own tooltip. While the pointer is over an
 * element its title is lifted off, so the browser never draws its grey box;
 * it goes back on the way out, and assistive tech keeps reading it.
 */
export function TitleTips() {
  const [tip, setTip] = useState<Tip | null>(null);
  useEffect(() => {
    let host: Element | null = null;
    let text = "";
    let timer = 0;
    const drop = () => {
      window.clearTimeout(timer);
      if (host && !host.hasAttribute("title")) host.setAttribute("title", text);
      host = null;
      setTip(null);
    };
    const over = (e: PointerEvent) => {
      if (e.pointerType !== "mouse" || !(e.target instanceof Element)) return;
      const next = e.target.closest("[title]");
      if (host && host.contains(e.target)) return;
      drop();
      const words = next?.getAttribute("title");
      if (!next || !words || next.tagName === "IFRAME") return;
      host = next;
      text = words;
      next.removeAttribute("title");
      timer = window.setTimeout(() => {
        const r = next.getBoundingClientRect();
        const below = r.top < 56;
        setTip({ text: words, x: Math.max(12, Math.min(window.innerWidth - 12, r.left + r.width / 2)), y: below ? r.bottom + 8 : r.top - 8, below });
      }, 260);
    };
    document.addEventListener("pointerover", over);
    document.addEventListener("pointerdown", drop);
    document.addEventListener("scroll", drop, true);
    document.documentElement.addEventListener("pointerleave", drop);
    return () => {
      drop();
      document.removeEventListener("pointerover", over);
      document.removeEventListener("pointerdown", drop);
      document.removeEventListener("scroll", drop, true);
      document.documentElement.removeEventListener("pointerleave", drop);
    };
  }, []);
  if (!tip) return null;
  return <div className="tiptext" aria-hidden="true" data-below={tip.below || undefined} style={{ left: tip.x, top: tip.y }}>{tip.text}</div>;
}
