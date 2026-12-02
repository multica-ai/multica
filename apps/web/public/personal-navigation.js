// CSP controls resource loads, not top-level navigation or new windows.
// Issue descriptions and old imports can contain arbitrary link targets.
(() => {
  const local = (value) => {
    try {
      const url = new URL(value, location.href);
      return url.origin === location.origin && ["http:", "https:", "blob:"].includes(url.protocol);
    } catch {
      return false;
    }
  };
  const open = window.open.bind(window);
  window.open = (url, ...args) => url && local(url) ? open(url, ...args) : null;
  function preventExternal(event) {
    const anchor = event.composedPath().find((node) => node instanceof HTMLAnchorElement);
    if (anchor && !local(anchor.href)) {
      event.preventDefault();
      event.stopImmediatePropagation();
    }
  }
  for (const event of ["click", "auxclick", "contextmenu", "dragstart"]) {
    window.addEventListener(event, preventExternal, true);
  }
})();
