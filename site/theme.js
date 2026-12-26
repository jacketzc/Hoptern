const toggle = document.querySelector("button");
const dark = matchMedia("(prefers-color-scheme: dark)");
let useDark = dark.matches;
toggle.hidden = false;
toggle.onclick = () => {
  useDark = !useDark;
  document.documentElement.style.colorScheme = useDark ? "dark" : "light";
  document.querySelector("source").media = useDark ? "all" : "not all";
};
