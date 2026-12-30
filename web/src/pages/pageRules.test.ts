/// <reference types="vite/client" />
import { expect, it } from "vitest";

// Every source file's text, keyed by its path under src/.
const code = Object.fromEntries(Object.entries(import.meta.glob<string>("../**/*.{ts,tsx}", { query: "?raw", import: "default", eager: true }))
  .filter(([name]) => !name.includes(".test."))
  .map(([name, text]) => [name.replace(/^(\.\.\/)+/, "").replace(/^\.\//, "pages/"), text]));
const sources = (folder: string) => Object.keys(code).filter(name => name.startsWith(`${folder}/`));
const imports = (text: string) => [...text.matchAll(/(?:\bfrom|\bimport)\s*\(?\s*["']([^"']+)["']/g)].map(match => match[1]);
const target = (file: string, path: string) => new URL(path, `file:///${file}`).pathname.slice(1);

const banned: [RegExp, string][] = [
  [/["'][^"']+\.css["']/, "imports CSS; put styles beside a component in ui/ or features/"],
  [/\bclassName\s*=/, "uses className; use a component from ui/ or features/"],
  [/\bstyle\s*=/, "uses style; use a component from ui/ or features/"],
  [/<h1\b/, "draws its own <h1>; pass title to a template"],
  [/<button\b/, "draws its own <button>; use a component from ui/"],
  [/<dialog\b/, "draws its own <dialog>; use a component from ui/ or features/"],
];

it("builds pages from components only", () => {
  const broken = sources("pages").flatMap(file => banned.filter(([rule]) => rule.test(code[file])).map(([, why]) => `${file} ${why}`));
  expect(broken).toEqual([]);
});

const uses = (text: string, names: string[]) => names.flatMap(name => Array<string>([...text.matchAll(new RegExp(`<${name}\\b`, "g"))].length).fill(name));

it("counts a template each time it is used", () => {
  expect(uses("<PanelPage><PanelPage/></PanelPage><GatePage/>", ["PanelPage", "GatePage"])).toEqual(["PanelPage", "PanelPage", "GatePage"]);
});

it("gives every page exactly one template", () => {
  const templates = [...new Set(sources("templates").map(file => file.split("/")[1]))].filter(name => name !== "page-layout")
    .map(name => name.replace(/(?:^|-)(\w)/g, (_, letter: string) => letter.toUpperCase()));
  // A folder under pages/ is one page, parts and all.
  const pages = new Map<string, string>();
  for (const file of sources("pages")) {
    const page = file.split("/").slice(0, 2).join("/");
    pages.set(page, `${pages.get(page) ?? ""}\n${code[file]}`);
  }
  const broken = [...pages].flatMap(([page, text]) => {
    const used = uses(text, templates);
    return used.length === 1 ? [] : [`${page} must render one template from templates/, but renders ${used.join(" and ") || "none"}`];
  });
  expect(pages.size).toBeGreaterThan(0);
  expect(broken).toEqual([]);
});

const barred = {
  ui: ["templates", "features", "pages", "frame"],
  templates: ["features", "pages", "frame"],
  features: ["templates", "pages", "frame"],
};

it("imports only downwards: pages, then features and templates, then ui", () => {
  const broken = Object.entries(barred).flatMap(([tier, above]) => sources(tier).flatMap(file =>
    imports(code[file]).filter(path => path.startsWith(".")).map(path => target(file, path))
      .filter(to => above.includes(to.split("/")[0]))
      .map(to => `${file} imports ${to}; ${tier}/ must not use ${to.split("/")[0]}/`)));
  expect(sources("ui").length).toBeGreaterThan(0);
  expect(broken).toEqual([]);
});
