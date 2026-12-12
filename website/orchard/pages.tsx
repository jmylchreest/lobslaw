import {
  Action,
  Chapters,
  Header,
  Hero,
  People,
  Recipes,
  Search,
} from "./components";
import {
  members,
  recipes,
  chapters,
  handbook,
  workshop,
  manual,
  brand,
} from "../content/hob";
import type { ReactNode } from "react";

const start = { title: "Get started", href: manual + "getting-started/" };
const workshopLink = {
  title: "Try the workshop",
  href: brand.repository + "#try-the-workshop",
};
export function WebsiteBar({
  docs,
  appearance,
}: {
  docs: string;
  appearance?: ReactNode;
}) {
  return (
    <Header
      {...brand}
      action={{ title: "Get Hob", href: docs + start.href }}
      links={[
        { title: "Workshop", href: "/" },
        { title: "Meet the team", href: "/team/" },
        { title: "Handbook", href: docs + "/" },
      ]}
      appearance={appearance}
    />
  );
}
export function HandbookBar({
  appearance,
  base,
  manifest,
}: {
  appearance?: ReactNode;
  base: string;
  manifest: string;
}) {
  return (
    <Header {...brand} appearance={appearance}>
      <Search base={base} manifest={manifest} />
    </Header>
  );
}
export function Welcome({ docs }: { docs: string }) {
  return (
    <>
      <Hero
        {...workshop}
        wide
        primary={workshopLink}
        secondary={{ title: "Read the handbook", href: docs + "/" }}
      />
      <div className="section-title">
        <h2>Meet some of the team</h2>
        <a href="/team/">Meet the team →</a>
      </div>
      <People members={members} compact />
    </>
  );
}
export function TeamPage({ docs }: { docs: string }) {
  return (
    <>
      <div className="introduction">
        <h1>Meet the team</h1>
        <p>
          Every hob has a job. Get to know the team in the sample workshop, then
          build your own around the work you do.
        </p>
      </div>
      <People members={members} />
      <div className="section-title">
        <h2>
          <em>Who would you add?</em>
        </h2>
        <Action title="Build your team" href={docs + start.href} />
      </div>
    </>
  );
}
export function Handbook() {
  return (
    <>
      <Hero
        {...handbook}
        primary={start}
        secondary={{
          title: "Install with Docker",
          href: manual + "getting-started/docker-compose/",
        }}
      />
      <div className="browse">
        <Recipes items={recipes} />
        <Chapters title="Explore the handbook" links={chapters} />
      </div>
    </>
  );
}
