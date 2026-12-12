import {
  Button,
  Group,
  Stack,
  MantineProvider,
  createTheme,
  Paper,
} from "@mantine/core";
import type { ReactNode } from "react";

const theme = createTheme({
  fontFamily: "var(--sans)",
  headings: { fontFamily: "var(--display)" },
  defaultRadius: "md",
});
export function Orchard({ children }: { children: ReactNode }) {
  return (
    <MantineProvider
      theme={theme}
      withGlobalClasses={false}
      withCssVariables={false}
    >
      {children}
    </MantineProvider>
  );
}

export type Link = { title: string; href: string };
export function Action({ title, href }: Link) {
  return (
    <Button
      component="a"
      href={href}
      size="md"
      color="var(--accent)"
      c="var(--paper)"
      rightSection={<span aria-hidden>→</span>}
    >
      {title}
    </Button>
  );
}

export function Search({ base, manifest }: { base: string; manifest: string }) {
  return (
    <div
      className="search"
      data-search=""
      data-search-base={base}
      data-search-manifest={manifest}
    >
      <button
        type="button"
        className="search-toggle"
        aria-label="Search the handbook"
        aria-expanded="false"
        aria-controls="searchPanel"
      >
        <svg viewBox="0 0 24 24" aria-hidden>
          <circle cx="10" cy="10" r="7" />
          <path d="m15 15 6 6" />
        </svg>
        <span>Search the handbook</span>
        <kbd>/</kbd>
      </button>
      <div className="search-panel" id="searchPanel" hidden>
        <input
          className="search-input"
          type="search"
          placeholder="Search the handbook…"
          aria-label="Find a guide"
          autoComplete="off"
        />
        <ul className="search-results" aria-label="Search results" />
        <p className="search-empty" hidden>
          No results.
        </p>
      </div>
    </div>
  );
}
export function Header({
  brand,
  logo,
  home,
  links = [],
  repository,
  children,
  appearance,
  action,
}: {
  brand: string;
  logo: string;
  home: string;
  links?: Link[];
  repository: string;
  children?: ReactNode;
  appearance?: ReactNode;
  action?: Link;
}) {
  return (
    <header className="mast">
      <div className="wrap bar">
        <a className="brand" href={home}>
          <img width="88" height="46" src={logo} alt={brand} />
          {children && <span>Handbook</span>}
        </a>
        {links.length > 0 && (
          <nav aria-label="Main">
            {links.map((l) => (
              <a href={l.href} key={l.title}>
                {l.title}
              </a>
            ))}
          </nav>
        )}
        {children}
        <a className="github" href={repository}>
          GitHub ↗
        </a>
        {appearance}
        {action && <Action {...action} />}
      </div>
    </header>
  );
}
export function Hero({
  title,
  emphasis,
  description,
  image,
  primary,
  secondary,
  wide = false,
}: {
  title: string;
  emphasis: string;
  description: string;
  image: string;
  primary: Link;
  secondary: Link;
  wide?: boolean;
}) {
  return (
    <section className={wide ? "hero wide" : "hero"}>
      <div>
        <h1>
          {title} <em>{emphasis}</em>
        </h1>
        <p>{description}</p>
        <Group gap="xl">
          <Action {...primary} />
          <a href={secondary.href}>{secondary.title} ↗</a>
        </Group>
      </div>
      <img src={"/" + image + ".webp"} alt="" />
    </section>
  );
}
export function Chapters({ title, links }: { title: string; links: Link[] }) {
  return (
    <nav className="chapters" aria-label={title}>
      <h2>{title}</h2>
      <ol>
        {links.map((l) => (
          <li key={l.href}>
            <a href={l.href}>
              {l.title}
              <span aria-hidden>↗</span>
            </a>
          </li>
        ))}
      </ol>
    </nav>
  );
}
export type Recipe = Link & { description: string; image: string };
export function Feature({ title, href, description, image }: Recipe) {
  return (
    <article>
      <img src={"/" + image + ".webp"} alt="" />
      <h2>{title}</h2>
      <p>{description}</p>
      <a href={href}>Read the guide →</a>
    </article>
  );
}
export function Recipes({ items }: { items: Recipe[] }) {
  if (!items.length) return null;
  return (
    <section className="recipes" data-recipes="" aria-label="Featured guides">
      <div aria-live="polite">
        {items.map((item) => (
          <Feature key={item.href} {...item} />
        ))}
      </div>
      {items.length > 1 && (
        <button type="button" hidden data-next="">
          Another guide ↻
        </button>
      )}
    </section>
  );
}
export type Member = {
  id: string;
  name: string;
  role: string;
  portrait: string;
  avatar: string;
  bio: string;
  summary: string;
  trait: string;
};
export function Portrait({
  member: m,
  compact = false,
  team = "/team/",
}: {
  member: Member;
  compact?: boolean;
  team?: string;
}) {
  if (compact)
    return (
      <Stack gap="md">
        <Group>
          <img width="94" height="94" src={"/" + m.avatar + ".webp"} alt="" />
          <div>
            <h3>{m.name}</h3>
            <strong>{m.role}</strong>
          </div>
        </Group>
        <p>{m.summary}</p>
        <a href={team + "#" + m.id}>Read {m.name}’s story ↗</a>
      </Stack>
    );
  return (
    <Paper component="article" className="bio" id={m.id} radius="lg" p="xl">
      <img src={"/" + m.portrait + ".webp"} alt="" />
      <h2>{m.name}</h2>
      <strong>{m.role}</strong>
      <p>{m.bio}</p>
      <em>{m.trait}</em>
    </Paper>
  );
}
export function People({
  members,
  compact = false,
}: {
  members: Member[];
  compact?: boolean;
}) {
  return (
    <section className="people">
      {members.map((member) => (
        <Portrait key={member.id} member={member} compact={compact} />
      ))}
    </section>
  );
}
