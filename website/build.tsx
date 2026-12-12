import { mkdirSync, writeFileSync } from "node:fs";
import { renderToStaticMarkup } from "react-dom/server";
import type { ReactNode } from "react";
import { Orchard } from "./orchard/components";
import {
  WebsiteBar,
  HandbookBar,
  Welcome,
  TeamPage,
  Handbook,
} from "./orchard/pages";

const docs = process.env.DOCS_URL || "http://127.0.0.1:18743";
const appearance = '{% include "layouts/appearance.html" %}';
function partial(name: string, contents: ReactNode) {
  const dir = ".generated/layouts";
  mkdirSync(dir, { recursive: true });
  const html = renderToStaticMarkup(<Orchard>{contents}</Orchard>);
  writeFileSync(
    dir + "/" + name + ".html",
    html.replace("APPEARANCE_SLOT", appearance),
  );
}
partial("navigation", <WebsiteBar docs={docs} appearance="APPEARANCE_SLOT" />);
partial(
  "docs-navigation",
  <HandbookBar
    base="{{ search_base }}"
    manifest="{{ search_manifest }}"
    appearance="APPEARANCE_SLOT"
  />,
);
partial("welcome", <Welcome docs={docs} />);
partial("portraits", <TeamPage docs={docs} />);
partial("handbook", <Handbook />);
