const KEEP = 200;

export const onLine = (f) => (f.line && f.line !== "assistant" ? f.title || f.line : "assistant");

/** The call so far as turns: what one side said in a row stays one turn, each sentence a part. */
export function extended(log, by, who, text) {
  const last = log.at(-1);
  const next = last?.by === by && last.who === who
    ? [...log.slice(0, -1), { ...last, parts: [...last.parts, text] }]
    : [...log, { by, who, parts: [text] }];
  return next.slice(-KEEP);
}

/** What you say or said. `again`: you paused and went on before it answered, so this is your last words and more, and
 *  stands in their place. */
export function yours(log, text, again) {
  const at = again ? log.findLastIndex((t) => t.by === "you") : -1;
  return at < 0 ? extended(log, "you", "you", text) : log.with(at, { ...log[at], parts: [...log[at].parts.slice(0, -1), text] });
}

/** The talker sends each sentence once, as it starts being spoken, and only what you finished saying as "you". */
export function logged(log, o, who) {
  if (o.you) log = yours(log, o.you, o.again);
  if (o.said) log = extended(log, "it", who, o.said);
  return log;
}

const words = (s) => s.toLowerCase().match(/[\p{L}\p{N}]+/gu) || [];
const yourLast = (rows) => rows.findLastIndex((r) => r.k === "you" || r.k === "fold");

/** Whether a turn on a call opens with all of your last one: you talked on while it began to answer. */
export function saidOn(rows, t) {
  const last = rows[yourLast(rows)]?.t, was = words(last?.prompt || ""), now = words(t.prompt || "");
  return last?.channel === "phone" && t.channel === "phone" && was.length > 2 && was.length < now.length && was.every((w, i) => w === now[i]);
}

/** The same in a transcript's rows, before a turn that says your last one over whole: what you said the first time goes,
 *  and with it any answer to it, unless you heard some of it. Work it did meanwhile stays. */
export function superseded(rows, heard) {
  const at = yourLast(rows);
  if (at < 0) return;
  const { t, ...row } = rows[at];
  rows[at] = row.k === "fold" && t.steps > 0 ? { ...row, t: { ...t, prompt: "The start of the next message" } } : { ...row, t, k: "anchor" };
  if (heard) return;
  const after = rows.splice(at + 1).flatMap((r) => (r.k !== "say" ? [r] : r.steps ? [{ ...r, k: "steps", text: "" }] : []));
  rows.push(...after);
}
