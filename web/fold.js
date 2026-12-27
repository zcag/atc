// The layout a touch screen gets: closed (a phone), upright (an opened foldable held tall) or wide (the same one held as
// a book, small tablets, a phone on its side). null is a mouse or a large tablet: the desktop layout. The keyboard never
// changes it, since only the width decides. Android passes the hinge itself through window.atcFold when it knows it.
export const layoutFor = (width, coarse) => (!coarse || width >= 1024 ? null : width < 600 ? "closed" : width < 740 ? "upright" : "wide");

/** Where the seam of a spread goes: the hinge when it is inside the window, else the middle. */
export const seamFor = (hinge, width, height) => ({
  x: hinge?.vertical && hinge.x > width * 0.3 && hinge.x < width * 0.7 ? hinge.x : width / 2,
  y: hinge && !hinge.vertical && hinge.y > height * 0.25 && hinge.y < height * 0.75 ? hinge.y : height / 2,
  gap: hinge?.gap || 0,
});

/** Half folded along the line this layout splits on: upright between top and bottom, the others between left and right. */
export const halfAlong = (layout, hinge) => !!hinge?.half && !!hinge.vertical === (layout !== "upright");

export const typingFor = (height, tallest, editing) => editing && height < tallest * 0.78;

export const FOLD = { layout: null, typing: false, half: false, hinge: null };

if (globalThis.document) {
  const root = document.documentElement, coarse = matchMedia("(pointer: coarse)"), tallest = {};
  const editing = () => { const a = document.activeElement; return !!a && (a.isContentEditable || /^(TEXTAREA|INPUT)$/.test(a.tagName)); };
  const flag = (name, on) => (on ? (root.dataset[name] = on === true ? "" : on) : delete root.dataset[name]);
  const read = () => {
    const w = innerWidth, h = innerHeight, layout = layoutFor(w, coarse.matches || !!window.AtcApp);
    tallest[w] = Math.max(tallest[w] || 0, h);
    const typing = !!layout && typingFor(h, tallest[w], editing()), half = !!layout && halfAlong(layout, FOLD.hinge);
    const seam = seamFor(FOLD.hinge, w, h);
    flag("fold", layout); flag("typing", typing); flag("half", half);
    root.style.setProperty("--seam-x", `${seam.x}px`);
    root.style.setProperty("--seam-y", `${seam.y}px`);
    root.style.setProperty("--seam-gap", `${seam.gap}px`);
    if (layout === FOLD.layout && typing === FOLD.typing && half === FOLD.half) return;
    Object.assign(FOLD, { layout, typing, half });
    dispatchEvent(new Event("atc-fold"));
  };
  window.atcFold = (hinge) => { FOLD.hinge = hinge; read(); };
  addEventListener("resize", read);
  coarse.addEventListener("change", read);
  document.addEventListener("focusin", read);
  document.addEventListener("focusout", () => setTimeout(read, 50));
  read();
}
