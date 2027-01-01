export const members = [
  {
    id: "bracken",
    name: "Bracken",
    role: "Chief of staff",
    avatar: "portrait-bracken",
    portrait: "scene-bracken",
    summary: "Turns a request into a plan and keeps track of the handoffs.",
    bio: "Give Bracken a tangled request and out comes a tidy list. He finds the right hob for each job and brings their answers back to you.",
    trait: "Always has a plan.",
  },
  {
    id: "hazel",
    name: "Hazel",
    role: "Researcher",
    avatar: "portrait-researcher",
    portrait: "scene-researcher",
    summary: "Finds sources and checks the claims behind each answer.",
    bio: "Hazel follows a question wherever the footnotes lead. She brings back sources you can read and tells you what she couldn’t check.",
    trait: "Follows every clue.",
  },
  {
    id: "quill",
    name: "Quill",
    role: "Report Writer",
    avatar: "portrait-writer",
    portrait: "scene-writer",
    summary: "Turns a pile of notes into a report you can share.",
    bio: "Quill likes a clean page and a good heading. Give him Hazel’s notes and he’ll put the key points up front.",
    trait: "Makes every word count.",
  },
  {
    id: "thorn",
    name: "Thorn",
    role: "Watchkeeper",
    avatar: "portrait-watchkeeper",
    portrait: "scene-watchkeeper",
    summary: "Keeps an eye on a source and flags changes that matter.",
    bio: "Thorn is happy to keep watch while you get on with your day. He rings the bell when something changes and shows you what he saw.",
    trait: "Keeps a steady watch.",
  },
  {
    id: "fern",
    name: "Fern",
    role: "Code Reviewer",
    avatar: "portrait-reviewer",
    portrait: "scene-reviewer",
    summary: "Reads pull requests carefully and spots what needs another look.",
    bio: "Fern used to check research sources; these days she reviews code. With her glasses on and a long scroll to hand, she checks each change and leaves a short note where it matters.",
    trait: "Reads every line.",
  },
  {
    id: "tinker",
    name: "Tinker",
    role: "Code Engineer",
    avatar: "portrait-engineer",
    portrait: "scene-engineer",
    summary: "Prepares code changes for you to review.",
    bio: "Tinker likes to find the small part that needs fixing. He prepares the change and brings it back for a careful look before it goes any further.",
    trait: "Has the right tool.",
  },
  {
    id: "moss",
    name: "Moss",
    role: "Custom",
    avatar: "portrait-custom",
    portrait: "scene-custom",
    summary: "Starts with a blank slate and a role you choose.",
    bio: "Moss arrives with a blank slate and room for your notes. You choose the work, write the instructions and decide which tools belong in the satchel.",
    trait: "Ready to learn your ways.",
  },
  {
    id: "clover",
    name: "Clover",
    role: "Daily Brief",
    avatar: "portrait-clover",
    portrait: "scene-clover",
    summary: "Reads the day and tells you what needs your attention.",
    bio: "Clover opens the book before the day gets busy. She gathers what needs your attention and suggests where to begin.",
    trait: "Starts the day with a page.",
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
    image: "scene-writer",
    href: manual + "recipes/morning-brief/",
  },
  {
    title: "Research a question",
    description:
      "Split a question into smaller tasks and bring the findings together in one answer.",
    image: "scene-researcher",
    href: manual + "features/research/",
  },
  {
    title: "Set a reminder",
    description:
      "Give a team member a one-off task for a specific time and check when it’s due.",
    image: "scene-bracken",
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
