// Colour theme for the site. "auto" follows the system setting via the
// light stylesheets' media query; "light" or "dark" is the visitor's pick,
// kept in localStorage. The light files are generated from the dark ones
// by scripts/sitetheme. Loaded in <head> so the page draws once.
(() => {
  const KEY = "funda-theme";
  const LABEL = { auto: "◐ Auto", light: "☀ Light", dark: "☾ Dark" };
  const apply = () => {
    const t = localStorage.getItem(KEY) || "auto";
    const media = t === "light" ? "all" : t === "dark" ? "not all" : "(prefers-color-scheme: light)";
    document.querySelectorAll("link[data-light]").forEach((l) => { l.media = media; });
    const b = document.getElementById("theme-toggle");
    if (b) b.textContent = LABEL[t];
  };
  apply();
  document.addEventListener("DOMContentLoaded", () => {
    apply();
    const b = document.getElementById("theme-toggle");
    if (!b) return;
    b.addEventListener("click", () => {
      const order = ["auto", "light", "dark"];
      const t = localStorage.getItem(KEY) || "auto";
      localStorage.setItem(KEY, order[(order.indexOf(t) + 1) % order.length]);
      apply();
    });
  });
})();
