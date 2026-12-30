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

/** What is wrong with a page's templates, if anything. */
function templateFault(text: string, templates: string[]) {
  const used = templates.flatMap(name => [...text.matchAll(new RegExp(`(\\breturn\\s*\\(?\\s*)?<${name}\\b`, "g"))].map(match => ({ name, whole: !!match[1] })));
  const names = [...new Set(used.map(use => use.name))];
  if (names.length !== 1) return `must use one template from templates/, but uses ${names.join(" and ") || "none"}`;
  if (used.some(use => !use.whole)) return `puts ${names[0]} inside something else; return it as the whole page`;
}

it("allows one template per view, never two at once", () => {
  const fault = (text: string) => templateFault(text, ["PanelPage", "GatePage"]);
  expect(fault("if (!a) return <PanelPage/>; return (\n  <PanelPage>a</PanelPage>)")).toBeUndefined();
  expect(fault("return <><PanelPage/><PanelPage/></>")).toContain("inside something else");
  expect(fault("return <PanelPage><PanelPage/></PanelPage>")).toContain("inside something else");
  expect(fault("if (!a) return <GatePage/>; return <PanelPage/>")).toContain("PanelPage and GatePage");
  expect(fault("return <p/>")).toContain("none");
});

it("gives every page one template", () => {
  const templates = [...new Set(sources("templates").map(file => file.split("/")[1]))].filter(name => name !== "page-layout")
    .map(name => name.replace(/(?:^|-)(\w)/g, (_, letter: string) => letter.toUpperCase()));
  // A folder under pages/ is one page, parts and all.
  const pages = new Map<string, string>();
  for (const file of sources("pages")) {
    const page = file.split("/").slice(0, 2).join("/");
    pages.set(page, `${pages.get(page) ?? ""}\n${code[file]}`);
  }
  const broken = [...pages].map(([page, text]) => [page, templateFault(text, templates)]).filter(([, fault]) => fault).map(found => found.join(" "));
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
