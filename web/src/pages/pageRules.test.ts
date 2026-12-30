/// <reference types="vite/client" />
import ts from "typescript";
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

/** A folder under pages/ is one page, parts and all. */
const folder = (file: string) => file.split("/").slice(0, 2).join("/");

/** What is wrong with how a page uses its template, if anything. */
function templateFault(files: Record<string, string>) {
  const parsed = Object.entries(files).map(([file, text]) => [file, ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)] as const);
  // Components that return a whole page. Using one inside another page is as bad as a second template.
  const views = new Set<string>();
  let drawn = new Set<string>(), faults: string[] = [], known = -1;
  // Finding one can reveal another that returns it.
  while (known !== views.size) {
    known = views.size;
    [drawn, faults] = [new Set(), []];
    for (const [file, source] of parsed) {
      const templates = new Map<string, string>(), renamed = new Map<string, string>();
      const visit = (node: ts.Node) => {
        if ((ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) && node.moduleSpecifier && ts.isStringLiteral(node.moduleSpecifier)) {
          const from = target(file, node.moduleSpecifier.text), template = from.startsWith("templates/"), page = from.startsWith("pages/");
          const named = ts.isImportDeclaration(node) && node.importClause && !node.importClause.name ? node.importClause.namedBindings : undefined;
          if (named && ts.isNamedImports(named)) for (const { name, propertyName } of named.elements) (template ? templates : renamed).set(name.text, (propertyName ?? name).text);
          else if (template) faults.push("must import its template by name");
          else if (page) faults.push("must import its own parts by name");
          if (page && !from.startsWith(`${folder(file)}/`)) faults.push(`must not use ${folder(from)}; share it from features/`);
          return;
        }
        if (ts.isIdentifier(node) && !ts.isJsxClosingElement(node.parent) && !(ts.isFunctionDeclaration(node.parent) && node.parent.name === node)) {
          const template = templates.get(node.text), name = template ?? renamed.get(node.text) ?? node.text;
          if (template || views.has(name)) {
            if (!ts.isJsxOpeningElement(node.parent) && !ts.isJsxSelfClosingElement(node.parent)) faults.push(`must use ${name} only as a tag`);
            else {
              if (template) drawn.add(template);
              const view = returnedBy(ts.isJsxOpeningElement(node.parent) ? node.parent.parent : node.parent);
              if (view) {
                views.add(view.name.text);
                returns(view.body).filter(tag => !templates.has(tag) && !views.has(renamed.get(tag) ?? tag)).forEach(() => faults.push(`has a view of ${view.name.text} with no template`));
              } else faults.push(`puts ${name} inside something else; return it as the whole page`);
            }
          }
        }
        ts.forEachChild(node, visit);
      };
      visit(source);
    }
  }
  return faults[0] ?? (drawn.size === 1 ? undefined : `must use one template from templates/, but uses ${[...drawn].join(" and ") || "none"}`);
}

/** The tag at the top of everything a component returns, or nothing where there is none. */
function returns(body: ts.Node) {
  const tags: string[] = [];
  const visit = (node: ts.Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (!ts.isReturnStatement(node)) return void ts.forEachChild(node, visit);
    let value = node.expression;
    while (value && ts.isParenthesizedExpression(value)) value = value.expression;
    tags.push(!value ? "" : ts.isJsxElement(value) ? value.openingElement.tagName.getText() : ts.isJsxSelfClosingElement(value) ? value.tagName.getText() : "");
  };
  visit(body);
  return tags;
}

/** The exported component that returns this element and nothing else. */
function returnedBy(element: ts.Node) {
  let node = element.parent;
  while (ts.isParenthesizedExpression(node)) node = node.parent;
  const component = ts.isReturnStatement(node) && ts.findAncestor(node, ts.isFunctionLike);
  if (!component || !ts.isFunctionDeclaration(component) || !ts.isSourceFile(component.parent)) return;
  const { name, body } = component;
  return name && body && component.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword) ? { name, body } : undefined;
}

it("allows one template per view, never two at once", () => {
  const from = 'import { PanelPage } from "../../templates/panel-page"; import { GatePage } from "../../templates/gate-page";';
  const fault = (body: string, imports = from) => templateFault({ "pages/files/Files.tsx": `${imports} export function Files() { ${body} }` });
  expect(fault("if (!a) return <PanelPage/>; return (<PanelPage>a</PanelPage>);")).toBeUndefined();
  for (const twice of ["return <><PanelPage/><PanelPage/></>;", "return <PanelPage><PanelPage/></PanelPage>;", "return a.map(() => { return <PanelPage/>; });"]) {
    expect(fault(twice), twice).toContain("puts PanelPage inside something else");
  }
  const renamed = 'import { PanelPage, PanelPage as Second } from "../../templates/panel-page";';
  expect(fault("return <PanelPage><Second/></PanelPage>;", renamed)).toContain("puts PanelPage inside something else");
  expect(fault("const Second = PanelPage; return <PanelPage><Second/></PanelPage>;")).toBe("must use PanelPage only as a tag");
  expect(fault("return <All.PanelPage/>;", 'import * as All from "../../templates/panel-page";')).toBe("must import its template by name");
  expect(fault("if (!a) return <GatePage/>; return <PanelPage/>;")).toContain("GatePage and PanelPage");
  expect(fault("return <p/>;")).toContain("none");
});

it("finds a second page behind another component, whichever view shows it", () => {
  const from = 'import { PanelPage } from "../../templates/panel-page"; ', extra = "export function Extra() { return <PanelPage/>; } ";
  const fault = (body: string, others: Record<string, string> = {}, imports = from + extra) => templateFault({ ...others, "pages/files/Files.tsx": `${imports} export function Files() { ${body} }` });
  expect(fault("return <Extra/>;")).toBeUndefined();
  expect(fault("return <PanelPage>{archived && <Extra/>}</PanelPage>;")).toContain("puts Extra inside something else");
  expect(fault("const Second = Extra; return <PanelPage><Second/></PanelPage>;")).toBe("must use Extra only as a tag");
  const parts = { "pages/files/Extra.tsx": from + extra, "pages/files/Outer.tsx": 'import { Extra } from "./Extra"; export function Outer() { return <Extra/>; }' };
  expect(fault("return <PanelPage>{archived && <Second/>}</PanelPage>;", parts, `${from} import { Outer as Second } from "./Outer";`)).toContain("puts Outer inside something else");
});

it("finds a view with no template, or one brought in by a side door", () => {
  const from = 'import { PanelPage } from "../../templates/panel-page"; ';
  const fault = (body: string, imports = "") => templateFault({ "pages/files/Files.tsx": `${from}${imports} export function Files() { ${body} }` });
  for (const bare of ["<p/>", "null", "<EmptyNote/>", "a && <p/>"]) expect(fault(`if (a) return ${bare}; return <PanelPage/>;`), bare).toBe("has a view of Files with no template");
  expect(fault("const names = a.map(b => { return b.name; }); return <PanelPage/>;")).toBeUndefined();
  expect(fault("return <PanelPage/>;", 'import Archive from "./Archive";')).toBe("must import its own parts by name");
  expect(fault("return <PanelPage/>;", 'export { Archive as Other } from "./Archive";')).toBe("must import its own parts by name");
  expect(fault("return <PanelPage/>;", 'import { Notes } from "../notes/Notes";')).toBe("must not use pages/notes; share it from features/");
});

it("gives every page one template", () => {
  const pages = new Map<string, Record<string, string>>();
  for (const file of sources("pages")) {
    const page = folder(file);
    pages.set(page, { ...pages.get(page), [file]: code[file] });
  }
  const broken = [...pages].map(([page, files]) => [page, templateFault(files)]).filter(([, fault]) => fault).map(found => found.join(" "));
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

it("draws templates from pages and the sign-in and loading screens only", () => {
  const gates = ["components/LoginGate", "frame/gates", "hearth/Hearth"];
  const uses = (file: string, wanted: (to: string) => boolean) => imports(code[file]).filter(path => path.startsWith(".")).map(path => target(file, path)).some(wanted);
  const drawing = Object.keys(code).filter(file => !/^(pages|templates)\//.test(file) && uses(file, to => to.startsWith("templates/")));
  expect(drawing.map(file => file.replace(/\.tsx?$/, "")).filter(file => !gates.includes(file))).toEqual([]);
  expect(sources("pages").filter(file => uses(file, to => gates.includes(to)))).toEqual([]);
});
