// Applies the saved colour theme before first paint (CSP forbids inline scripts, so this tiny
// classic script is loaded synchronously from <head>). Keep in sync with src/ui/theme.ts.
(function () {
  var pref = "auto";
  try {
    var v = localStorage.getItem("inkalibi.theme");
    if (v === "light" || v === "dark") pref = v;
  } catch (e) {}
  var dark = pref === "dark" || (pref === "auto" && window.matchMedia && matchMedia("(prefers-color-scheme: dark)").matches);
  var root = document.documentElement;
  if (dark) root.classList.add("theme-dark");
  root.setAttribute("data-theme-pref", pref);
})();
