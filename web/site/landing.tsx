import { AnimatePresence, LayoutGroup, MotionConfig, motion, useReducedMotion, useScroll, useTransform } from "motion/react";
import { useEffect, useRef, useState, type ReactNode, type TouchEvent } from "react";

import { Call } from "@/components/brand/call";
import { Glyph } from "@/components/brand/marks";

import { NAV, NOT, REPO, RUN, RUN_FACTS, SCREENS, doc, type ScreenId } from "./content";
import { Estimator } from "./cost";
import { Arms, Bordure, CallButton, Folio, LineButton, Terminal, Tinctures, tabKeys } from "./devices";
import { Hero } from "./hero";
import { Routes } from "./routes";
import { Walk } from "./walk";

// Only the screens the page shows, so the build ships nothing it never loads.
const shots = import.meta.glob<string>("../../docs/web/screens/{overview,email,inbound-raw,analytics,domains,webhooks,palette,sms-conversations,sms-senders,sms-lookup,costs,setup,phones}-{light,dark}.webp", {
  eager: true,
  query: "?url",
  import: "default",
});
const shot = (name: string) => shots[`../../docs/web/screens/${name}.webp`] ?? "";

/** The section in view, for the nav pennant. */
function useSection(ids: readonly string[]) {
  const [active, setActive] = useState<string | null>(null);
  useEffect(() => {
    const io = new IntersectionObserver(
      (entries) => {
        for (const e of entries) if (e.isIntersecting) setActive(e.target.id);
      },
      { rootMargin: "-45% 0px -50% 0px" },
    );
    const hero = document.getElementById("top");
    const leave = new IntersectionObserver(([e]) => {
      if (e?.isIntersecting) setActive(null);
    }, { rootMargin: "0px 0px -60% 0px" });
    for (const id of ids) {
      const el = document.getElementById(id);
      if (el) io.observe(el);
    }
    if (hero) leave.observe(hero);
    return () => {
      io.disconnect();
      leave.disconnect();
    };
  }, [ids]);
  return active;
}

/** True while the ink hero is under the bar, so the bar can stay ink-on-paper inverted. */
function useOverHero() {
  const [over, setOver] = useState(true);
  useEffect(() => {
    const hero = document.getElementById("top");
    if (!hero) return;
    const io = new IntersectionObserver(([e]) => setOver(e?.isIntersecting ?? false), { rootMargin: "-56px 0px 0px 0px", threshold: 0 });
    io.observe(hero);
    return () => io.disconnect();
  }, []);
  return over;
}

/** Flip the page theme and remember it; exported so the toggle stays a stable handler. */
function toggleTheme() {
  const next = document.documentElement.getAttribute("data-theme") !== "dark";
  document.documentElement.setAttribute("data-theme", next ? "dark" : "light");
  try {
    localStorage.setItem("herald.theme", next ? "dark" : "light");
  } catch {
    // storage blocked: the choice still applies to this page
  }
}

/** Light/dark switch for the landing page; remembers the choice for the next visit. */
function ThemeToggle() {
  const [dark, setDark] = useState<boolean | null>(null);
  useEffect(() => {
    const sync = () => setDark(document.documentElement.getAttribute("data-theme") === "dark");
    sync();
    const mo = new MutationObserver(sync);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    return () => mo.disconnect();
  }, []);
  return (
    <button
      type="button"
      className="bar-theme"
      aria-label="Toggle colour theme"
      aria-pressed={dark === null ? undefined : dark}
      title="Toggle colour theme"
      onClick={toggleTheme}
    >
      <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <circle cx="12" cy="12" r="8.25" fill="none" stroke="currentColor" strokeWidth="1.6" />
        <path d="M12 3.75a8.25 8.25 0 0 1 0 16.5Z" fill="currentColor" />
      </svg>
    </button>
  );
}

const NAV_IDS = NAV.map((n) => n.id);

function Nav() {
  const active = useSection(NAV_IDS);
  const overHero = useOverHero();
  const [open, setOpen] = useState(false);
  const menuRef = useRef<HTMLElement>(null);
  const menuButtonRef = useRef<HTMLButtonElement>(null);
  // How far down the page you are, drawn as a bordure that fills the bar's lower edge.
  const { scrollYProgress } = useScroll();
  const width = useTransform(scrollYProgress, (v) => `${Math.min(1, Math.max(0, v)) * 100}%`);

  // When the menu opens, move focus into it and trap it there until it closes.
  useEffect(() => {
    if (!open) return;
    const menu = menuRef.current;
    if (!menu) return;
    const focusables = menu.querySelectorAll<HTMLElement>("a[href]");
    focusables[0]?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setOpen(false);
        menuButtonRef.current?.focus();
        return;
      }
      if (e.key !== "Tab") return;
      const items = Array.from(focusables);
      const first = items[0];
      const last = items[items.length - 1];
      if (!first || !last) return;
      if (e.shiftKey && document.activeElement === first) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && document.activeElement === last) {
        e.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [open]);

  return (
    <header className={`bar${overHero && !open ? " on-ink" : ""}`}>
      <div className="wrap bar-in">
        <a className="brand" href="#top" onClick={() => setOpen(false)}>
          <Glyph className="brand-glyph" />
          <span>herald</span>
        </a>
        <nav aria-label="Sections" className="bar-nav">
          <LayoutGroup>
            <ul>
              {NAV.map((n) => (
                <li key={n.id}>
                  <a href={`#${n.id}`} aria-current={active === n.id ? "location" : undefined}>
                    {active === n.id && <motion.span layoutId="pennant" className="pennant-l" transition={{ type: "spring", duration: 0.4, bounce: 0 }} />}
                    <span>{n.label}</span>
                  </a>
                </li>
              ))}
            </ul>
          </LayoutGroup>
        </nav>
        <a className="bar-gh" href={REPO}>
          GitHub
        </a>
        <ThemeToggle />
        <button
          ref={menuButtonRef}
          type="button"
          className="bar-menu"
          aria-expanded={open}
          aria-controls="menu"
          onClick={() => setOpen((o) => !o)}
        >
          {open ? "Close" : "Menu"}
        </button>
      </div>
      <nav ref={menuRef} id="menu" className="sheet" aria-label="Menu" hidden={!open}>
        {NAV.map((n) => (
          <a key={n.id} href={`#${n.id}`} onClick={() => setOpen(false)}>
            {n.label}
          </a>
        ))}
        <a href={doc("ROADMAP.md")} onClick={() => setOpen(false)}>
          Roadmap
        </a>
      </nav>
      <div className="bar-progress" aria-hidden="true">
        <motion.i style={{ width }} />
      </div>
    </header>
  );
}

/** A section's opening: its plate, its headline, one line of what it is. */
function Head({ n, tag, id, title, children }: { n: string; tag: string; id: string; title: string; children: ReactNode }) {
  return (
    <header className="sec-head">
      <Folio n={n}>{tag}</Folio>
      <h2 id={id}>{title}</h2>
      <p>{children}</p>
    </header>
  );
}

function Doors() {
  return (
    <section className="routes" id="routes" aria-labelledby="routes-title">
      <div className="wrap">
        <Head n="01" tag="Routes" id="routes-title" title="Any door in. Any door out.">
          How mail travels is your choice, per domain: a provider pushing over HTTPS, your own port 25, SES, any relay. Every route lands in the same place.
        </Head>
        <Routes />
      </div>
    </section>
  );
}

function Status() {
  return (
    <section className="bw" id="status" aria-labelledby="bw-title">
      <Bordure />
      <div className="wrap bw-grid">
        <header className="bw-head">
          <Folio n="03">Status colour</Folio>
          <h2 id="bw-title">Readable in black and white</h2>
          <p>
            Status colour in herald comes from heraldry. Each tincture carries its own hatch, the way heralds printed colour in plain ink, so a bounce
            still reads as a bounce on paper, in grayscale or to a colour-blind reader.
          </p>
          <p className="quiet">Delivered mail stays plain. Only the exceptions carry a texture, so they are the loudest thing on screen.</p>
        </header>
        <Tinctures />
      </div>
    </section>
  );
}

const SCREEN_IDS = SCREENS.map((s) => s.id);

function Screen({ file, alt }: { file: string; alt: string }) {
  const phones = file === "phones";
  const [w, h] = phones ? [2880, 1944] : [2880, 1800];
  return (
    <>
      <img className="only-light" src={shot(`${file}-light`)} alt={alt} width={w} height={h} loading="lazy" decoding="async" />
      <img className="only-dark" src={shot(`${file}-dark`)} alt={alt} width={w} height={h} loading="lazy" decoding="async" />
    </>
  );
}

function Dashboard() {
  const [cur, setCur] = useState<ScreenId>("overview");
  const touchStartX = useRef<number | null>(null);
  const s = SCREENS.find((x) => x.id === cur) ?? SCREENS[0];
  const onKey = tabKeys("tab", SCREEN_IDS, cur, setCur);

  const step = (dir: 1 | -1) => {
    const i = SCREEN_IDS.indexOf(cur);
    const next = SCREEN_IDS[(i + dir + SCREEN_IDS.length) % SCREEN_IDS.length];
    if (next) setCur(next);
  };

  // Swipe left/right on the screenshot frame to move between screens on touch.
  const onTouchStart = (e: TouchEvent<HTMLDivElement>) => {
    touchStartX.current = e.touches[0]?.clientX ?? null;
  };
  const onTouchEnd = (e: TouchEvent<HTMLDivElement>) => {
    if (touchStartX.current === null) return;
    const dx = (e.changedTouches[0]?.clientX ?? 0) - touchStartX.current;
    touchStartX.current = null;
    if (Math.abs(dx) < 48) return;
    step(dx < 0 ? 1 : -1);
  };

  if (!s) return null;
  return (
    <section className="dash" id="dashboard" aria-labelledby="dash-title">
      <div className="wrap">
        <Head n="04" tag="Dashboard" id="dash-title" title="See what happened first">
          Each screen opens with one picture of its state and keeps the raw data a click away. Everything you can click is a call to the public API.
        </Head>

        <div className="screens-bar">
          <div className="tabs-l" role="tablist" aria-label="Dashboard screens">
            {SCREENS.map((x) => (
              <button
                key={x.id}
                type="button"
                role="tab"
                id={`tab-${x.id}`}
                aria-selected={cur === x.id}
                aria-controls="screen-panel"
                tabIndex={cur === x.id ? 0 : -1}
                onClick={() => setCur(x.id)}
                onKeyDown={onKey}
              >
                {cur === x.id && <motion.span layoutId="tab-pennant" className="tab-pennant" transition={{ type: "spring", duration: 0.4, bounce: 0 }} />}
                <span>{x.label}</span>
              </button>
            ))}
          </div>
          <p className="screen-desc" aria-live="polite">
            {s.desc}
          </p>
        </div>

        <div
          className={`frame${s.id === "phone" ? " frame-phones" : ""}`}
          id="screen-panel"
          role="tabpanel"
          aria-labelledby={`tab-${cur}`}
          onTouchStart={onTouchStart}
          onTouchEnd={onTouchEnd}
        >
          <div className="frame-img">
            <AnimatePresence initial={false} mode="popLayout">
              <motion.div key={cur} className="frame-layer" initial={{ opacity: 0, scale: 0.985 }} animate={{ opacity: 1, scale: 1 }} exit={{ opacity: 0 }} transition={{ duration: 0.28, ease: [0.2, 0, 0, 1] }}>
                <Screen file={s.file} alt={`herald dashboard, ${s.label.toLowerCase()}: ${s.desc}`} />
              </motion.div>
            </AnimatePresence>
          </div>
        </div>
      </div>
    </section>
  );
}

function Cost() {
  return (
    <section className="cost" id="cost" aria-labelledby="cost-title">
      <div className="wrap">
        <Head n="05" tag="Cost" id="cost-title" title="What a month of mail costs">
          herald itself is free to self-host under FSL-1.1-ALv2; the only per-message bill is your provider's. Pick a volume, edit the rates, and watch the arithmetic -
          every number here is an illustration computed from what you see, not a quote. In the app the Cost screen adds SMS volumes, manual monthly costs,
          a cost-over-time chart and Invico's own SES and SNS reference rates.
        </Head>
        <Estimator />
      </div>
    </section>
  );
}

function Run() {
  return (
    <section className="run island" id="run" aria-labelledby="run-title">
      <div className="wrap run-grid">
        <div className="run-main">
          <Folio n="06">Run it</Folio>
          <h2 id="run-title">Yours to run</h2>
          <p className="run-lede">
            Docker and a terminal are enough. Then <code>herald init</code> makes your first project and prints its API key once.
          </p>
          <Terminal lines={RUN} out={'{"status":"ready"}'} />
        </div>
        <dl className="facts">
          {RUN_FACTS.map((f, i) => (
            <div key={f.k}>
              <dt>
                <span className="fn">{String(i + 1).padStart(2, "0")}</span>
                {f.k}
              </dt>
              <dd>{f.v}</dd>
            </div>
          ))}
        </dl>
      </div>
    </section>
  );
}

/** Struck from the roll as it scrolls up the screen, in step with the scroll. */
function Struck({ what, why }: { what: string; why: string }) {
  const row = useRef<HTMLLIElement>(null);
  const { scrollYProgress } = useScroll({ target: row, offset: ["start 90%", "start 60%"] });
  const fade = useTransform(scrollYProgress, [0, 1], [1, 0.5]);
  return (
    <li ref={row}>
      <span className="what">
        <motion.span style={{ opacity: fade }}>{what}</motion.span>
        <motion.i className="strike" aria-hidden="true" style={{ scaleX: scrollYProgress }} />
      </span>
      <span className="why">{why}</span>
    </li>
  );
}

function Not() {
  return (
    <section className="not" aria-labelledby="not-title">
      <div className="wrap">
        <header className="not-head">
          <Folio n="07">The rules</Folio>
          <h2 id="not-title">What herald will never do</h2>
        </header>
        <ul>
          {NOT.map((n) => (
            <Struck key={n.what} what={n.what} why={n.why} />
          ))}
        </ul>
      </div>
    </section>
  );
}

/** The bookend: the page closes the way it opened, with the call sounding, now from herald's own arms. */
function Close() {
  const glyph = useRef<SVGSVGElement>(null);
  const reduce = useReducedMotion();
  return (
    <section className="close island" aria-labelledby="close-title">
      <Call bell={glyph} mode={reduce ? "still" : "listen"} wave={30} spread={0.66} clear={40} />
      <div className="wrap close-in">
        <div className="close-copy">
          <h2 id="close-title">v1.12 is shipped. Run it yourself.</h2>
          <p>
            One binary plus Postgres replaces a hosted email, SMS and voice API: send, receive, two-way SMS and voice conversations, programmable voice,
            cross-channel OTP verification, expiring agent inboxes, sandbox simulations, provider cost estimates with manual costs and charts, audiences,
            campaign compliance and broadcasts, push, suppression, metrics and 32 MCP tools - in English or Czech, WCAG 2.2 AA - with no telemetry and
            no per-message bill. The 1.x API is additive-only.
          </p>
          <div className="ctas">
            <CallButton href={doc("ROADMAP.md")} onInk>
              Read the roadmap
            </CallButton>
            <LineButton href={REPO} onInk>
              View on GitHub
            </LineButton>
          </div>
        </div>
        <Arms glyph={glyph} />
      </div>
    </section>
  );
}

function Footer() {
  return (
    <footer className="foot island">
      <div className="wrap foot-grid">
        <div className="foot-brand">
          <Glyph className="brand-glyph" />
          <span>herald</span>
          <p>Self-hosted email, SMS and push, source-available under FSL-1.1-ALv2.</p>
        </div>
        <nav aria-label="Project">
          <h2>Project</h2>
          <a href={REPO}>Source on GitHub</a>
          <a href={doc("ROADMAP.md")}>Roadmap</a>
          <a href={doc("CONTRIBUTING.md")}>Contributing</a>
          <a href={doc("SECURITY.md")}>Security</a>
        </nav>
        <nav aria-label="Docs">
          <h2>Docs</h2>
          <a href={doc("docs/architecture.md")}>Architecture</a>
          <a href={doc("docs/api.md")}>API</a>
          <a href={doc("docs/development.md")}>Development</a>
          <a href={doc("docs/design/system.md")}>Design system</a>
        </nav>
      </div>
      <Bordure className="bordure-foot" count={56} />
    </footer>
  );
}

/** The whole page, as both the prerender and the browser render it. */
export function Site() {
  return (
    <MotionConfig reducedMotion="user">
      <Landing />
    </MotionConfig>
  );
}

function Landing() {
  return (
    <>
      <a className="skip" href="#routes">
        Skip to the routes
      </a>
      <Nav />
      <main>
        <Hero />
        <Doors />
        <Walk />
        <Status />
        <Dashboard />
        <Cost />
        <Run />
        <Not />
        <Close />
      </main>
      <Footer />
    </>
  );
}
