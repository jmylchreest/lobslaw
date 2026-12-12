export const members = [
  {
    id: "bracken",
    name: "Bracken",
    role: "Chief of staff",
    avatar: "hob-face",
    portrait: "hob-walking",
    summary: "Turns a request into a plan and keeps track of the handoffs.",
    bio: "Give Bracken a tangled request and out comes a tidy list. He finds the right hob for each job and brings their answers back to you.",
    trait: "Always has a plan.",
  },
  {
    id: "fern",
    name: "Fern",
    role: "Research",
    avatar: "fern-avatar",
    portrait: "fern-working",
    summary: "Follows the clues and checks the sources behind each claim.",
    bio: "Fern reads the footnotes first. She tracks down sources, asks before opening a private notebook and flags what she can’t verify.",
    trait: "Reads every footnote.",
  },
  {
    id: "pip",
    name: "Pip",
    role: "Reports",
    avatar: "pip-avatar",
    portrait: "pip-working",
    summary: "Turns a pile of notes into a report you can share.",
    bio: "Pip likes a clean page and a good heading. Give him Fern’s notes and he’ll turn them into a report with the key points up front.",
    trait: "Makes every word count.",
  },
];
export const manual = "/docs/v/current/";
export const chapters = [
  ["First steps", "getting-started"],
  ["Configuration", "configuration"],
  ["Models and connections", "configuration/providers"],
  ["Skills and tools", "features/skills"],
  ["Jobs and schedules", "features/scheduler"],
  ["Permissions and approvals", "security/task-approvals"],
  ["Backups and recovery", "archive"],
  ["CLI reference", "operating/cli"],
].map(([title, slug]) => ({ title, href: manual + slug + "/" }));
export const recipes = [
  {
    title: "Schedule a morning brief",
    description:
      "Choose what your team should check and set a time for your first daily report.",
    image: "fern-working",
    href: manual + "recipes/morning-brief/",
  },
  {
    title: "Research a question",
    description:
      "Split a question into smaller tasks and bring the findings together in one answer.",
    image: "hob-listening",
    href: manual + "features/research/",
  },
  {
    title: "Set a reminder",
    description:
      "Give a team member a one-off task for a specific time and check when it’s due.",
    image: "pip-working",
    href: manual + "features/commitments/",
  },
];
export const workshop = {
  title: "A team",
  emphasis: "of your own.",
  description:
    "Run an AI team on your own server. Give each member a job, from checking sources to writing reports, and add new members as you go.",
  image: "work",
};
export const handbook = {
  title: "The Hob",
  emphasis: "handbook",
  description:
    "From your first sign-in to a working team. Install Hob, connect a model and decide what needs your approval.",
  image: "key",
};
export const brand = {
  brand: "Hob",
  logo: "/wordmark-hob.webp",
  home: "/",
  repository: "https://github.com/jmylchreest/lobslaw",
};
