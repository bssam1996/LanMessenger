"use strict";

const systemColorScheme = window.matchMedia("(prefers-color-scheme: dark)");

function applyTheme(preference) {
  if (!["system", "light", "dark"].includes(preference)) preference = "system";
  const root = document.documentElement;
  root.dataset.themePreference = preference;
  const theme = preference === "system" ? (systemColorScheme.matches ? "dark" : "light") : preference;
  root.dataset.theme = theme;
  document.querySelector('meta[name="theme-color"]').content = theme === "dark" ? "#131b19" : "#f7f9f6";
}

applyTheme(document.documentElement.dataset.themePreference);

systemColorScheme.addEventListener("change", () => {
  if (document.documentElement.dataset.themePreference === "system") applyTheme("system");
});
