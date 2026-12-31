import type { ReactNode } from "react";
import { matchRoutes, type Location, type Params, type RouteObject } from "react-router-dom";
import type { IconName } from "../hearth/Icon";
import type { Desk } from "./DeskProvider";

export interface Page {
  path: string;
  /** Shown in the browser tab. */
  title?: string;
  element: ReactNode;
  menu?: {
    icon: IconName;
    label: string;
    /** Header position. Phones show the first four, then More. */
    tab?: number;
    /** Name in search, if different. False hides it there. */
    search?: string | false;
  };
  /** Menu page to keep lit. */
  parent?: string;
  /** Shows the hob list beside the page. */
  layout?: "chat" | "jobs";
  /** Hides the header on phones. */
  detail?: true;
  /** Shows chat beside the page, with this hob or the lead. */
  chat?: (params: Readonly<Params>, desk: Desk) => string | undefined;
  /** No menu or header. */
  bare?: true;
}

export type MenuPage = Page & { menu: NonNullable<Page["menu"]> };

const PHONE_TABS = 4;

export const menuPages = (pages: readonly Page[]) => pages.filter((page): page is MenuPage => !!page.menu);

export const headerTabs = (pages: readonly Page[]) =>
  menuPages(pages).filter(page => page.menu.tab !== undefined).sort((a, b) => a.menu.tab! - b.menu.tab!);

export const phoneTabs = (pages: readonly Page[]) => headerTabs(pages).slice(0, PHONE_TABS);

export function morePages(pages: readonly Page[]) {
  const bar = new Set(phoneTabs(pages));
  return menuPages(pages).filter(page => !bar.has(page));
}

export function matchPage(pages: readonly Page[], location: Pick<Location, "pathname">) {
  const match = matchRoutes(pages as (Page & RouteObject)[], location)?.at(-1);
  return match && { page: match.route, params: match.params };
}

export const litPath = (page?: Page) => page && (page.parent ?? page.path);

/** Approvals light the Home tab without being Home. */
export function currentPath(page?: Page) {
  const lit = litPath(page);
  return lit && (page!.path === lit || page!.path.startsWith(`${lit}/`)) ? lit : undefined;
}
