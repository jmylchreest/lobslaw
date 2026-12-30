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

/** What is wrong with how a page uses its template, if anything. */
function templateFault(files: Record<string, string>) {
  const drawn: string[] = [], faults: string[] = [];
  for (const [file, text] of Object.entries(files)) {
    const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
    const real = new Map<string, string>();
    const visit = (node: ts.Node) => {
      if ((ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) && node.moduleSpecifier && ts.isStringLiteral(node.moduleSpecifier)) {
        if (!target(file, node.moduleSpecifier.text).startsWith("templates/")) return;
        const named = ts.isImportDeclaration(node) && node.importClause && !node.importClause.name ? node.importClause.namedBindings : undefined;
        if (!named || !ts.isNamedImports(named)) return void faults.push("must import its template by name");
        for (const { name, propertyName } of named.elements) real.set(name.text, (propertyName ?? name).text);
        return;
      }
      const template = ts.isIdentifier(node) && real.get(node.text);
      if (template && !ts.isJsxClosingElement(node.parent)) {
        if (!ts.isJsxOpeningElement(node.parent) && !ts.isJsxSelfClosingElement(node.parent)) faults.push(`must use ${template} only as a tag`);
        else {
          drawn.push(template);
          if (!isWholeView(ts.isJsxOpeningElement(node.parent) ? node.parent.parent : node.parent)) faults.push(`puts ${template} inside something else; return it as the whole page`);
        }
      }
      ts.forEachChild(node, visit);
    };
    visit(source);
  }
  const names = [...new Set(drawn)];
  return faults[0] ?? (names.length === 1 ? undefined : `must use one template from templates/, but uses ${names.join(" and ") || "none"}`);
}

/** True when an exported component returns this element and nothing else. */
function isWholeView(element: ts.Node) {
  let node = element.parent;
  while (ts.isParenthesizedExpression(node)) node = node.parent;
  if (!ts.isReturnStatement(node)) return false;
  const component = ts.findAncestor(node, ts.isFunctionLike);
  return !!component && ts.isFunctionDeclaration(component) && ts.isSourceFile(component.parent) && !!component.modifiers?.some(m => m.kind === ts.SyntaxKind.ExportKeyword);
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

it("gives every page one template", () => {
  // A folder under pages/ is one page, parts and all.
  const pages = new Map<string, Record<string, string>>();
  for (const file of sources("pages")) {
    const page = file.split("/").slice(0, 2).join("/");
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
