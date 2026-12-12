import {
  Action,
  Header,
  Hero,
  Chapters,
  Feature,
  People,
  Portrait,
  Recipes,
  Search,
} from "./components";
import {
  workshop,
  handbook,
  members,
  chapters,
  recipes,
  brand,
} from "../content/hob";
import * as Pages from "./pages";
import type { StoryObj } from "@storybook/react-vite";
export default { title: "Orchard", tags: ["autodocs"] };
const primary = { title: "Get started", href: "#start" };
const secondary = { title: "Install with Docker", href: "#docker" };
export const PrimaryAction: StoryObj<typeof Action> = {
  render: Action,
  args: primary,
};
export const Navigation: StoryObj<typeof Header> = {
  render: Header,
  args: {
    ...brand,
    links: [
      { title: "Workshop", href: "/" },
      { title: "Meet the team", href: "/team/" },
    ],
  },
};
export const HandbookBar = () => (
  <Header {...brand}>
    <Search base="/_search/" manifest="" />
  </Header>
);
export const Introduction: StoryObj<typeof Hero> = {
  render: Hero,
  args: { ...handbook, primary, secondary },
};
export const Homepage: StoryObj<typeof Hero> = {
  render: Hero,
  args: {
    ...workshop,
    wide: true,
    primary: { title: "Try the workshop", href: "#" },
    secondary: { title: "Read the handbook", href: "#" },
  },
};
export const ChapterList: StoryObj<typeof Chapters> = {
  render: Chapters,
  args: { title: "Explore the handbook", links: chapters },
};
export const FeaturedGuide: StoryObj<typeof Feature> = {
  render: (args) => (
    <div className="recipes" style={{ maxWidth: 460 }}>
      <Feature {...args} />
    </div>
  ),
  args: recipes[0],
};
export const RecipeSelector: StoryObj<typeof Recipes> = {
  render: (args) => (
    <div style={{ maxWidth: 460 }}>
      <Recipes {...args} />
    </div>
  ),
  args: { items: recipes },
};
export const SingleRecipe = () => <Recipes items={recipes.slice(0, 1)} />;
export const Biography: StoryObj<typeof Portrait> = {
  render: (args) => (
    <div style={{ maxWidth: 380 }}>
      <Portrait {...args} />
    </div>
  ),
  args: { member: members[1], compact: false },
};
export const Team: StoryObj<typeof People> = {
  render: People,
  args: { members, compact: false },
};
export const Handbook = () => <Pages.Handbook />;
export const Website = () => <Pages.Welcome docs="/docs" />;
export const MeetTheTeam = () => (
  <Pages.TeamPage docs="/docs" />
);
