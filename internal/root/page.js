const main = document.querySelector("main"), msg = document.getElementById("msg"), acts = document.querySelector(".acts");
const base = location.pathname.replace(/\/$/, ""), ask = main.dataset.mode === "ask";

const say = (text, bad) => { msg.textContent = text; msg.className = bad ? "bad" : ""; };
const post = async (path, body) => {
  const r = await fetch(base + path, { method: "POST", body: body && JSON.stringify(body), headers: body ? { "Content-Type": "application/json" } : {} });
  if (!r.ok) throw new Error((await r.text()).trim());
  return r.status === 204 ? null : r.json();
};

let late = false;
function draw({ state, exit, failed }) {
  acts.hidden = !["waiting", "expired"].includes(state);
  if (state === "waiting" && late) say("");
  late = state === "expired";
  if (state === "running") say("Approved. Running now.");
  if (state === "done") say(exit ? `It ran and failed: ${failed || `exit code ${exit}`}.` : "Done.", !!exit);
  if (state === "denied") say("Denied. Nothing ran.");
  if (state === "expired") say(`This ran out of time at ${main.dataset.until} and nothing ran. You can still approve it.`);
}

// The page was opened for this one answer, so it goes away once there is nothing to read; a failure stays.
const leave = (s) => { if (answered && !s.exit) setTimeout(() => close(), 1500); };
let answered = false;

async function follow() {
  let drawn = main.dataset.state;
  for (;;) {
    try {
      const s = await (await fetch(`${base}/state`)).json();
      if (s.state !== drawn) draw(s);
      drawn = s.state;
      if (!["waiting", "expired", "running"].includes(s.state)) return leave(s);
    } catch {}
    await new Promise((ok) => setTimeout(ok, 1500));
  }
}

async function sign(query) {
  const { publicKey } = await post(`/sign?${new URLSearchParams({ seen: main.dataset.seen || "", ...query })}`);
  const cred = ask
    ? await navigator.credentials.get({ publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(publicKey) })
    : await navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(publicKey) });
  await post("/approve", cred.toJSON());
}

acts.addEventListener("click", async (e) => {
  const what = e.target.closest("button")?.dataset.do;
  if (!what) return;
  const all = [...acts.querySelectorAll("button")];
  all.forEach((b) => (b.disabled = true));
  say("");
  try {
    if (what === "deny") await post("/deny");
    else await sign(what === "hour" ? { hour: 1 } : {});
    answered = true;
    if (ask) draw(await (await fetch(`${base}/state`)).json());
    else { acts.hidden = true; say("Added. You can close this page."); }
  } catch (err) {
    say(err.name === "NotAllowedError" ? "Your device didn't confirm it was you. Nothing ran." : err.message, true);
  }
  all.forEach((b) => (b.disabled = false));
});

if (ask) { draw({ state: main.dataset.state, exit: +main.dataset.exit }); follow(); }
