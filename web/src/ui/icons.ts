// Authored stroke icon set: 24 × 24 grid, 2px stroke, round caps — one family.
import { s } from "./dom";

const P: Record<string, string[]> = {
  undo: ["M9 6 4 11l5 5", "M4 11h10a5 5 0 0 1 0 10h-3"],
  trash: ["M4 7h16", "M9 7V4h6v3", "M6 7l1 13h10l1-13", "M10 11v6", "M14 11v6"],
  eraser: ["M14.5 4.5 20 10l-9 9H6l-3-3 11.5-11.5Z", "M9.5 9.5 15 15", "M11 19h9"],
  copy: ["M9 9h11v11H9z", "M5 15H4V4h11v1"],
  link: ["M10 14a4 4 0 0 0 5.7 0l3.6-3.6a4 4 0 0 0-5.7-5.7L12 6.3", "M14 10a4 4 0 0 0-5.7 0l-3.6 3.6a4 4 0 0 0 5.7 5.7L12 17.7"],
  crown: ["M4 18h16", "M4 15 3 7l5 4 4-6 4 6 5-4-1 8H4Z"],
  chat: ["M4 5h16v11H9l-5 4V5Z", "M8 9h8", "M8 12h5"],
  send: ["M4 12 20 4l-6 16-3-7-7-1Z", "M11 13l9-9"],
  close: ["M6 6l12 12", "M18 6 6 18"],
  play: ["M7 4.5v15L19 12 7 4.5Z"],
  pause: ["M8 5v14", "M16 5v14"],
  check: ["M4.5 12.5 9.5 17.5 19.5 6.5"],
  skip: ["M5 5l7 7-7 7", "M13 5l7 7-7 7"],
  moon: ["M19 14.5A7.5 7.5 0 1 1 9.5 5a6 6 0 0 0 9.5 9.5Z"],
  eye: ["M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12Z", "M12 9.2a2.8 2.8 0 1 1 0 5.6 2.8 2.8 0 0 1 0-5.6Z"],
  brush: ["M14 4l6 6-8.5 8.5-6-6L14 4Z", "M5.5 12.5 3 21l8.5-2.5"],
  users: ["M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7Z", "M2.5 20c.6-3.6 3.2-6 6.5-6s5.9 2.4 6.5 6", "M16 4.5a3.3 3.3 0 0 1 0 6.3", "M18 14c2 .7 3.2 2.8 3.5 6"],
  door: ["M5 21V4h9v17", "M14 6h4v15", "M3 21h18", "M11 12.5v.5"],
  spark: ["M12 3v5", "M12 16v5", "M3 12h5", "M16 12h5", "M7 7l2 2", "M15 15l2 2", "M17 7l-2 2", "M9 15l-2 2"],
  lock: ["M6 11h12v9H6z", "M8.5 11V8a3.5 3.5 0 0 1 7 0v3"],
  menu: ["M4 7h16", "M4 12h16", "M4 17h16"],
  expand: ["M14 4h6v6", "M20 4l-7 7", "M10 20H4v-6", "M4 20l7-7"],
  ghost: ["M6 20V10a6 6 0 0 1 12 0v10l-2-1.5-2 1.5-2-1.5-2 1.5-2-1.5L6 20Z", "M10 10v1", "M14 10v1"],
  stamp: ["M9 4h6v5l2 3H7l2-3V4Z", "M5 15h14v3H5z", "M7 21h10"],
  globe: ["M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18Z", "M3 12h18", "M12 3c2.5 2.6 3.7 5.6 3.7 9s-1.2 6.4-3.7 9c-2.5-2.6-3.7-5.6-3.7-9S9.5 5.6 12 3Z"],
  dot: ["M12 11.9v.2"],
  sound: ["M4 9.5h3.5L12 5.5v13l-4.5-4H4z", "M15.5 9a4 4 0 0 1 0 6", "M18.5 6.5a7.5 7.5 0 0 1 0 11"],
  mute: ["M4 9.5h3.5L12 5.5v13l-4.5-4H4z", "M16 9.5l5 5", "M21 9.5l-5 5"],
  shuffle: ["M5 5h14v14H5z", "M9 9h.01", "M15 9h.01", "M12 12h.01", "M9 15h.01", "M15 15h.01"],
  trophy: ["M8 4h8v5a4 4 0 0 1-8 0V4Z", "M8 6H5a3 3 0 0 0 3 4", "M16 6h3a3 3 0 0 1-3 4", "M12 13v4", "M8.5 20h7", "M9.5 17h5v3h-5z"],
  sun: ["M12 8a4 4 0 1 1 0 8 4 4 0 0 1 0-8Z", "M12 2.5v2", "M12 19.5v2", "M2.5 12h2", "M19.5 12h2", "M5.3 5.3l1.4 1.4", "M17.3 17.3l1.4 1.4", "M18.7 5.3l-1.4 1.4", "M6.7 17.3l-1.4 1.4"],
  auto: ["M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18Z", "M12 3v18", "M12 7h4", "M12 11h6", "M12 15h5"],
  target: ["M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18Z", "M12 7.5a4.5 4.5 0 1 0 0 9 4.5 4.5 0 0 0 0-9Z", "M12 11.9v.2"],
  mask: ["M3.5 7c3-1.5 14-1.5 17 0 .5 5-2.5 10-8.5 10S3 12 3.5 7Z", "M7.5 10.5c1-.8 2.2-.8 3 0", "M13.5 10.5c1-.8 2.2-.8 3 0"],
  shield: ["M12 3 5 6v5c0 4.5 3 8 7 10 4-2 7-5.5 7-10V6l-7-3Z", "M9 12l2 2 4-4"],
  next: ["M9 5l7 7-7 7"],
  clock: ["M12 4a8.5 8.5 0 1 0 0 17 8.5 8.5 0 0 0 0-17Z", "M12 8.5v4.5l3 2", "M10 2h4"],
  drop: ["M12 3c3 4.5 7 8 7 12a7 7 0 0 1-14 0c0-4 4-7.5 7-12Z"],
};

export type IconName = keyof typeof P;

export function icon(name: IconName, cls = "icon"): SVGSVGElement {
  const paths = P[name] ?? [];
  const svg = s("svg", {
    viewBox: "0 0 24 24",
    width: 24,
    height: 24,
    fill: "none",
    stroke: "currentColor",
    "stroke-width": 2,
    "stroke-linecap": "round",
    "stroke-linejoin": "round",
    "aria-hidden": "true",
    focusable: "false",
    class: cls,
  });
  for (const d of paths) svg.appendChild(s("path", { d }));
  return svg;
}
