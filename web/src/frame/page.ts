import type { ReactNode } from "react";
import { matchRoutes, type Location, type Params, type RouteObject } from "react-router-dom";
import type { IconName } from "../ui/icon";
import type { Desk } from "./DeskProvider";

export interface Page {
  path: string;
  /** Shown in the browser tab. */
  title?: string;
  element: ReactNode;
  menu?: {
    icon: IconName;
    label: string;
    /** Header position. */
    tab?: number;
    /** In the phone bar, around Ask; the rest go in More. */
    phone?: true;
  };
  /** Menu page to keep lit. */
  parent?: string;
  /** Shows the hob list beside the page. */
  layout?: "chat";
  /** Hides the header on phones. */
  detail?: true;
  /** Shows chat beside the page, with this hob or the lead. */
  chat?: (params: Readonly<Params>, desk: Desk) => string | undefined;
  /** No menu or header. */
  bare?: true;
}

export type MenuPage = Page & { menu: NonNullable<Page["menu"]> };

export const menuPages = (pages: readonly Page[]) => pages.filter((page): page is MenuPage => !!page.menu);

export const headerTabs = (pages: readonly Page[]) =>
  menuPages(pages).filter(page => page.menu.tab !== undefined).sort((a, b) => a.menu.tab! - b.menu.tab!);

export const phoneTabs = (pages: readonly Page[]) => headerTabs(pages).filter(page => page.menu.phone);

export function morePages(pages: readonly Page[]) {
  const bar = new Set(phoneTabs(pages));
  return menuPages(pages).filter(page => !bar.has(page));
}

export function matchPage(pages: readonly Page[], location: Pick<Location, "pathname">) {
  const match = matchRoutes(pages as (Page & RouteObject)[], location)?.at(-1);
  return match && { page: match.route, params: match.params };
}

export const litPath = (page?: Page) => page && (page.parent ?? page.path);

/** "page" on the page itself, "true" inside its section. */
export const currentMark = (page: Page | undefined, to: string) => litPath(page) !== to ? undefined : page!.path === to ? "page" : "true";
