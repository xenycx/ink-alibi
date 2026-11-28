import { en, type Dict, type Key } from "./en";
import { ka } from "./ka";
import type { Lang } from "../net/types";

export type { Key } from "./en";
export type UILang = Lang;

const STORE_KEY = "inkalibi.lang";
const dicts: Record<UILang, Dict> = { en, ka };

function detect(): UILang {
  try {
    const saved = localStorage.getItem(STORE_KEY);
    if (saved === "en" || saved === "ka") return saved;
  } catch {
    /* storage blocked */
  }
  const nav = (navigator.language || "en").toLowerCase();
  return nav.startsWith("ka") ? "ka" : "en";
}

let current: UILang = detect();
let rules = new Intl.PluralRules(current);
const listeners = new Set<(l: UILang) => void>();

export function lang(): UILang {
  return current;
}

export function setLang(l: UILang): void {
  if (l === current) return;
  current = l;
  rules = new Intl.PluralRules(l);
  try {
    localStorage.setItem(STORE_KEY, l);
  } catch {
    /* ignore */
  }
  document.documentElement.lang = l;
  document.title = t("app.name");
  for (const fn of listeners) fn(l);
}

export function onLangChange(fn: (l: UILang) => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

export type Params = Record<string, string | number>;

function fill(s: string, params?: Params): string {
  if (!params) return s;
  return s.replace(/\{(\w+)\}/g, (m, k: string) => (k in params ? String(params[k]) : m));
}

/** Translate a key. Params replace {name} placeholders. Result is plain text (use textContent). */
export function t(key: Key, params?: Params): string {
  return fill(dicts[current][key] ?? en[key], params);
}

/** Keys that have _one/_other forms, given without the suffix. */
type PluralBase = Key extends infer K ? (K extends `${infer B}_one` ? B : never) : never;

/** Plural-aware translation: tn("count.players", 3) → "3 players". {n} is filled automatically. */
export function tn(base: PluralBase, n: number, params?: Params): string {
  const cat = rules.select(n) === "one" ? "one" : "other";
  return t(`${base}_${cat}` as Key, { n: formatNum(n), ...params });
}

export function formatNum(n: number): string {
  return new Intl.NumberFormat(current).format(n);
}

/** Join names as a natural list ("Ana, Beso and Gio"). */
export function formatList(items: string[]): string {
  try {
    return new Intl.ListFormat(current, { style: "long", type: "conjunction" }).format(items);
  } catch {
    return items.join(", ");
  }
}

/** Translate an error code from the server; unknown codes fall back to a generic message. */
export function errorText(code: string): string {
  const key = `err.${code}` as Key;
  return key in en ? t(key) : t("err.generic");
}

export function hasKey(key: string): key is Key {
  return key in en;
}

document.documentElement.lang = current;
