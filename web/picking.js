const UPLOAD_MS = 60_000;

let until = 0;

/** Follows every file field: the gallery, the camera and the file picker cover the page, so it goes to the background while one is open. */
export function watchPicking(target = document) {
  const on = (type, end) =>
    target.addEventListener(type, (e) => e.target?.type === "file" && (until = end()), true);
  on("click", () => Infinity);
  on("change", () => Date.now() + UPLOAD_MS);
  on("cancel", () => 0);
}

/** A file is being picked or may still be uploading, so a reload would lose it. */
export const picking = () => Date.now() < until;
