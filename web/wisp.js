const ITEM = /^\/[a-z][a-z-]*\/\d+$/;

export function wispLinks(text, hosts, max = 3) {
  const out = [];
  if (!text || !hosts?.length) return out;
  for (const [raw] of text.matchAll(/https?:\/\/[^\s<>()[\]"'`]+/g)) {
    let u;
    try { u = new URL(raw.replace(/[.,;:!?*_~]+$/, "")); } catch { continue; }
    const path = u.pathname.replace(/\/$/, "");
    const one = [["m", u.searchParams.get("m")], ["d", u.searchParams.get("d")]].find(([, v]) => /^\d+$/.test(v || ""));
    if (!hosts.includes(u.origin) || !(ITEM.test(path) || (path === "/drafts" && one?.[0] === "d"))) continue;
    const ref = u.origin + path + (one ? `?${one[0]}=${one[1]}` : "");
    if (!out.includes(ref)) out.push(ref);
    if (out.length >= max) break;
  }
  return out;
}

export const themeWisp = (el, scheme) => (scheme === "light" || scheme === "dark" ? el.setAttribute("theme", scheme) : el.removeAttribute("theme"));

let LOADED = null;
export function loadWisp(server) {
  return (LOADED ||= new Promise((done) => {
    const defined = () => !!customElements.get("wisp-embed");
    if (defined()) return done(true);
    const s = document.createElement("script");
    s.src = `${server}/embed.js`;
    s.async = true;
    s.onload = () => Promise.race([customElements.whenDefined("wisp-embed"), new Promise((r) => setTimeout(r, 3000))]).then(() => done(defined()));
    s.onerror = () => done(false);
    document.head.append(s);
  }));
}

const OBSERVERS = new Map(), WAITING = new Map();
export function whenNear(el, fn) {
  const root = el.closest(".tx");
  let io = OBSERVERS.get(root);
  if (!io) {
    io = new IntersectionObserver((es) => {
      for (const e of es) {
        if (!e.isIntersecting) continue;
        const f = WAITING.get(e.target);
        WAITING.delete(e.target);
        io.unobserve(e.target);
        f?.();
      }
    }, { root, rootMargin: "600px 0px" });
    OBSERVERS.set(root, io);
  }
  WAITING.set(el, fn);
  io.observe(el);
  return () => { WAITING.delete(el); io.unobserve(el); };
}
