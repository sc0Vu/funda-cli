// Colour theme, applied before the page draws. "auto" follows the system
// setting; "light" or "dark" is the user's pick, kept in localStorage.
// app.js adds the header button that cycles through them.
(() => {
  const saved = localStorage.getItem("funda-theme");
  if (saved === "light" || saved === "dark") document.documentElement.dataset.theme = saved;
})();
