// Light or dark theme. The page follows the device setting, unless the
// visitor chose the other theme with the button in the header; choosing the
// device's own theme again goes back to following the device. This script is
// loaded in <head> without defer, so the page is painted in the right theme
// from the start. Without JS, the button stays hidden and the device decides.
(function () {
  "use strict";
  var KEY = "theme";
  var root = document.documentElement;
  var system = window.matchMedia("(prefers-color-scheme: dark)");
  var choice = "";
  try { choice = localStorage.getItem(KEY) || ""; } catch (_) {}
  if (choice !== "light" && choice !== "dark") choice = "";

  function systemTheme() { return system.matches ? "dark" : "light"; }
  function current() { return choice || systemTheme(); }

  function apply() {
    if (choice) root.setAttribute("data-theme", choice);
    else root.removeAttribute("data-theme");
    var dark = current() === "dark";
    // The browser bar takes the colour of the page.
    document.querySelectorAll('meta[name="theme-color"]').forEach(function (m) {
      m.setAttribute("content", dark ? "#131316" : "#ffffff");
    });
    document.querySelectorAll("[data-theme-toggle]").forEach(function (b) {
      b.setAttribute("aria-pressed", dark ? "true" : "false");
    });
  }

  apply();
  system.addEventListener("change", apply);

  document.addEventListener("DOMContentLoaded", function () {
    document.querySelectorAll("[data-theme-toggle]").forEach(function (b) { b.hidden = false; });
    apply();
  });
  document.addEventListener("click", function (e) {
    var b = e.target instanceof Element && e.target.closest("[data-theme-toggle]");
    if (!b) return;
    var next = current() === "dark" ? "light" : "dark";
    choice = next === systemTheme() ? "" : next;
    try {
      if (choice) localStorage.setItem(KEY, choice);
      else localStorage.removeItem(KEY);
    } catch (_) {}
    apply();
  });
})();
