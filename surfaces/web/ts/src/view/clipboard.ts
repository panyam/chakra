// copyText copies text, and returns false when the browser refuses. It works on
// a page opened by IP address too. That page isn't on HTTPS, so its browser has
// no clipboard API. near is where the helper goes, since a modal dialog makes
// the rest of the page unselectable.
export async function copyText(text: string, near: Node): Promise<boolean> {
  if (navigator.clipboard) {
    return navigator.clipboard.writeText(text).then(
      () => true,
      () => false,
    );
  }
  const area = document.createElement("textarea");
  area.value = text;
  area.readOnly = true;
  area.style.position = "fixed";
  area.style.opacity = "0";
  near.appendChild(area);
  area.select();
  const ok = document.execCommand("copy");
  area.remove();
  return ok;
}
