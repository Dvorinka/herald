import { AnimatePresence, LayoutGroup, MotionConfig, motion, useInView, useReducedMotion, useScroll, useTransform } from "motion/react";
import { useEffect, useRef, useState } from "react";

import { Call } from "@/components/brand/call";
import { Journey, type JourneyStep } from "@/components/brand/devices";
import { Glyph } from "@/components/brand/marks";

import { NAV, NOT, RECEIVE_CURL, REPO, RUN, SCREENS, SEND_CURL, WEBHOOK_REQUEST, doc, type ScreenId } from "./content";
import { Bordure, CallButton, Code, Ladder, LineButton, Receipt, Terminal, Tinctures } from "./devices";
import { Hero } from "./hero";
import { Routes } from "./routes";

// Only the screens the page shows, so the build ships nothing it never loads.
const shots = import.meta.glob<string>("../../docs/web/screens/{overview,email,inbound-raw,domains,webhooks,palette,phones}-{light,dark}.webp", {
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

const NAV_IDS = NAV.map((n) => n.id);

function Nav() {
  const active = useSection(NAV_IDS);
  const overHero = useOverHero();
  return (
    <header className={overHero ? "bar on-ink" : "bar"}>
      <div className="wrap bar-in">
        <a className="brand" href="#top">
          <Glyph className="brand-glyph" />
          <span>herald</span>
        </a>
        <nav aria-label="Sections">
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
      </div>
    </header>
  );
}

const SEND_STEPS: JourneyStep[] = [
  { key: "a", label: "Accepted", meta: "202, em_01M9…", status: "queued", state: "done" },
  { key: "c", label: "Checked", meta: "not suppressed", status: "delivered", state: "done" },
  { key: "q", label: "Queued", meta: "Postgres outbox", status: "queued", state: "done" },
  { key: "s", label: "Sent", meta: "via SES", status: "sent", state: "done" },
  { key: "d", label: "Delivered", meta: "250 2.0.0 OK", status: "delivered", state: "terminal", tincture: "vert" },
];

function SendJourney() {
  const ref = useRef<HTMLDivElement>(null);
  const seen = useInView(ref, { once: true, margin: "0px 0px -20% 0px" });
  return (
    <div ref={ref} className="device-card">
      <div className="device-head">One email, start to finish</div>
      {seen ? <Journey steps={SEND_STEPS} play /> : <div className="journey-space" />}
    </div>
  );
}

function How() {
  return (
    <section className="how" id="how" aria-labelledby="how-title">
      <div className="wrap">
        <header className="sec-head">
          <h2 id="how-title">Out and in, on the record</h2>
          <p>
            herald owns everything around delivery: the API, the outbox, inbound storage, suppressions and the event log. How mail
            travels is your choice, and every route lands in the same place.
          </p>
        </header>

        <Routes />

        <article className="split">
          <div className="split-text">
            <h3>Send</h3>
            <p>
              One request. herald checks the suppression list before anything leaves, keeps the message in a Postgres outbox, and
              hands it to your provider. Transient errors back off on their own, and an <code>Idempotency-Key</code> means a retried
              request never sends twice.
            </p>
            <Code label="Send an email">{SEND_CURL}</Code>
          </div>
          <SendJourney />
        </article>

        <article className="split split-flip">
          <div className="split-text">
            <h3>Receive</h3>
            <p>
              Pick the door. Keep port 25 closed and let a provider push the raw message over HTTPS: a Cloudflare Email Worker, SES,
              anything that can POST. Or point your MX at herald and it listens on port 25 itself. Either way the message is stored
              before it is acknowledged, and you can fetch it back byte for byte.
            </p>
            <Code label="Push an inbound message">{RECEIVE_CURL}</Code>
          </div>
          <div className="device-card">
            <div className="device-head">Stored before it is acknowledged</div>
            <Receipt />
          </div>
        </article>

        <article className="notify">
          <div className="notify-text">
            <h3>Tell your app</h3>
            <p>
              Every transition is an event your app can subscribe to, signed with the Standard Webhooks scheme. When your endpoint is
              down, herald keeps trying on a schedule, and after five days of failure it switches the endpoint off and says so.
            </p>
          </div>
          <div className="device-card notify-ladder">
            <div className="device-head">Retries after a failed delivery</div>
            <Ladder />
          </div>
          <Code label="A signed webhook">{WEBHOOK_REQUEST}</Code>
        </article>
      </div>
    </section>
  );
}

function Status() {
  return (
    <section className="bw" aria-labelledby="bw-title">
      <Bordure />
      <div className="wrap bw-grid">
        <header className="bw-head">
          <h2 id="bw-title">Readable in black and white</h2>
          <p>
            Status colour in herald comes from heraldry. Each tincture carries its own hatch, after the convention heralds used to
            print colour in plain ink, so a bounce still reads as a bounce in grayscale, on paper, or to a colour-blind reader.
          </p>
          <p className="quiet">Delivered mail stays plain. Only the exceptions carry a texture, so they are the loudest thing on screen.</p>
        </header>
        <Tinctures />
      </div>
    </section>
  );
}

function Screen({ id, alt, lazy = true }: { id: string; alt: string; lazy?: boolean }) {
  return (
    <>
      <img className="only-light" src={shot(`${id}-light`)} alt={alt} width={2880} height={1800} loading={lazy ? "lazy" : "eager"} decoding="async" />
      <img className="only-dark" src={shot(`${id}-dark`)} alt={alt} width={2880} height={1800} loading="lazy" decoding="async" />
    </>
  );
}

function Dashboard() {
  const [cur, setCur] = useState<ScreenId>("overview");
  const s = SCREENS.find((x) => x.id === cur) ?? SCREENS[0];
  // The screen lies back on its way in and sits up flat by the time it is read.
  const stage = useRef<HTMLDivElement>(null);
  const { scrollYProgress } = useScroll({ target: stage, offset: ["start end", "start 30%"] });
  const rotateX = useTransform(scrollYProgress, [0, 1], [16, 0]);
  const scale = useTransform(scrollYProgress, [0, 1], [0.93, 1]);
  return (
    <section className="dash" id="dashboard" aria-labelledby="dash-title">
      <div className="wrap">
        <header className="sec-head sec-head-wide">
          <h2 id="dash-title">A dashboard that leads with what happened</h2>
          <p>
            Each screen opens with one picture of its state and keeps the raw data a click away. Everything you can click is a call to
            the public API, and the dashboard offers you that call as cURL.
          </p>
        </header>

        <div className="tabs-l" role="tablist" aria-label="Dashboard screens">
          {SCREENS.map((x) => (
            <button key={x.id} type="button" role="tab" id={`tab-${x.id}`} aria-selected={cur === x.id} aria-controls="screen-panel" onClick={() => setCur(x.id)}>
              {cur === x.id && <motion.span layoutId="tab-pennant" className="tab-pennant" transition={{ type: "spring", duration: 0.4, bounce: 0 }} />}
              <span>{x.label}</span>
            </button>
          ))}
        </div>

        <figure className="frame" id="screen-panel" role="tabpanel" aria-labelledby={`tab-${cur}`}>
          <motion.div ref={stage} className="frame-img" style={{ rotateX, scale, transformPerspective: 1600 }}>
            <AnimatePresence initial={false} mode="popLayout">
              <motion.div key={cur} className="frame-layer" initial={{ opacity: 0, scale: 0.985 }} animate={{ opacity: 1, scale: 1 }} exit={{ opacity: 0 }} transition={{ duration: 0.28, ease: [0.2, 0, 0, 1] }}>
                <Screen id={s.id} alt={`herald dashboard, ${s.label.toLowerCase()} screen: ${s.caption}`} />
              </motion.div>
            </AnimatePresence>
          </motion.div>
          <figcaption>{s.caption}</figcaption>
        </figure>

        <figure className="phones">
          <img className="only-light" src={shot("phones-light")} alt="Three dashboard screens on a phone: overview, one bounced email, and a failing webhook endpoint" width={2880} height={1944} loading="lazy" decoding="async" />
          <img className="only-dark" src={shot("phones-dark")} alt="Three dashboard screens on a phone: overview, one bounced email, and a failing webhook endpoint" width={2880} height={1944} loading="lazy" decoding="async" />
          <figcaption>
            Composed for a 390 px screen, not squeezed onto one. Screens show sample data from the dashboard&apos;s development mock.
          </figcaption>
        </figure>
      </div>
    </section>
  );
}

function Run() {
  return (
    <section className="run" id="run" aria-labelledby="run-title">
      <div className="wrap run-grid">
        <div>
          <h2 id="run-title">Yours to run</h2>
          <p className="run-lede">
            Docker and a terminal are enough. Then <code>herald init</code> makes your first project and prints its API key once.
          </p>
          <Terminal lines={RUN} out={'{"status":"ready"}'} />
        </div>
        <dl className="facts">
          <div>
            <dt>One Go binary and PostgreSQL</dt>
            <dd>No queue, no cache, no second service. A Postgres outbox does the work, so a second replica is safe.</dd>
          </div>
          <div>
            <dt>Your mail stays in your database</dt>
            <dd>Raw inbound messages, events and suppressions live in your Postgres. Nothing reports back anywhere.</dd>
          </div>
          <div>
            <dt>The contract comes first</dt>
            <dd>
              The <a href={doc("api/openapi.yaml")}>OpenAPI spec</a> is written before the code, and the dashboard&apos;s client is
              generated from it.
            </dd>
          </div>
          <div>
            <dt>MIT, written clean-room</dt>
            <dd>No code taken from the projects it learned from. Dependencies stay MIT, Apache or BSD.</dd>
          </div>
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
        <h2 id="not-title">What herald will never do</h2>
        <ul>
          {NOT.map((n) => (
            <Struck key={n.what} what={n.what} why={n.why} />
          ))}
        </ul>
      </div>
    </section>
  );
}

/** The bookend: the page closes the way it opened, with the call sounding. */
function Close() {
  const glyph = useRef<SVGSVGElement>(null);
  const reduce = useReducedMotion();
  return (
    <section className="close on-ink" aria-labelledby="close-title">
      <Call bell={glyph} mode={reduce ? "still" : "listen"} wave={30} spread={0.66} clear={40} />
      <div className="wrap close-in">
        <Glyph ref={glyph} className="close-glyph" />
        <h2 id="close-title">Follow v0.1 as it lands</h2>
        <p>
          The first install replaces a hosted email API for a production app. v0.1 ships once it has carried that app&apos;s mail for
          two weeks without losing or duplicating a message.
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
    </section>
  );
}

function Footer() {
  return (
    <footer className="foot">
      <div className="wrap foot-grid">
        <div className="foot-brand">
          <Glyph className="brand-glyph" />
          <span>herald</span>
          <p>Self-hosted email, MIT licensed.</p>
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
      <a className="skip" href="#how">
        Skip to how it works
      </a>
      <Nav />
      <main>
        <Hero />
        <How />
        <Status />
        <Dashboard />
        <Run />
        <Not />
        <Close />
      </main>
      <Footer />
    </>
  );
}
