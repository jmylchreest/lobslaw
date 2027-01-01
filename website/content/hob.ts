export const members = [
  {
    id: "bracken",
    name: "Bracken",
    role: "Chief of staff",
    avatar: "portrait-bracken",
    portrait: "scene-bracken",
    summary: "Turns a request into a plan and keeps track of the handoffs.",
    bio: "Bracken has kept the Hollow Lane workshop longer than anyone can remember, and the lantern has never once gone out. Bring him a tangled request and he’ll turn it into a tidy list, hand each part to the right hob and bring their answers back to you. He’s patient, a little old-fashioned, and quietly proud of his team.",
    trait: "Always has a plan.",
  },
  {
    id: "hazel",
    name: "Hazel",
    role: "Researcher",
    avatar: "portrait-researcher",
    portrait: "scene-researcher",
    summary: "Finds sources and checks the claims behind each answer.",
    bio: "Hazel grew up among the library shelves and never quite left. She follows a question wherever the footnotes lead, comes home with leaves in her hat and sources you can read, and tells you plainly what she couldn’t check. Ask her anything; she loves it when a question is hard.",
    trait: "Follows every clue.",
  },
  {
    id: "quill",
    name: "Quill",
    role: "Report Writer",
    avatar: "portrait-writer",
    portrait: "scene-writer",
    summary: "Turns a pile of notes into a report you can share.",
    bio: "Quill has written every report the workshop has ever sent out, and he still sharpens his quill before each one. Give him a heap of Hazel’s notes and he’ll put the key points first and the next steps at the end. He grumbles about long sentences, then quietly fixes them.",
    trait: "Makes every word count.",
  },
  {
    id: "thorn",
    name: "Thorn",
    role: "Watchkeeper",
    avatar: "portrait-watchkeeper",
    portrait: "scene-watchkeeper",
    summary: "Keeps an eye on a source and flags changes that matter.",
    bio: "Thorn once kept the beacon on the ridge, and he has never lost the habit of looking out. Point him at a page or a feed and he’ll watch it through the night, ringing the bell only when something changes that you’d want to know about. He says little, misses nothing and is never late.",
    trait: "Keeps a steady watch.",
  },
  {
    id: "fern",
    name: "Fern",
    role: "Code Reviewer",
    avatar: "portrait-reviewer",
    portrait: "scene-reviewer",
    summary: "Reads pull requests carefully and spots what needs another look.",
    bio: "Fern spent years checking Hazel’s sources before the workshop took on code, and now she reads every pull request line by line. She’s strict and fair: her notes say exactly what’s wrong, why it matters and what would fix it. Nothing gets past her, and she’d rather ask than guess.",
    trait: "Reads every line.",
  },
  {
    id: "tinker",
    name: "Tinker",
    role: "Code Engineer",
    avatar: "portrait-engineer",
    portrait: "scene-engineer",
    summary: "Prepares code changes for you to review.",
    bio: "Tinker can’t walk past a squeaky hinge without reaching for his wrench. He prepares code changes on his own bench, tests them, and brings them back for a careful look before anything leaves the workshop. He’s cheerful, tidy with his tools and happiest with something to mend.",
    trait: "Has the right tool.",
  },
  {
    id: "moss",
    name: "Moss",
    role: "Custom",
    avatar: "portrait-custom",
    portrait: "scene-custom",
    summary: "Starts with a blank slate and a role you choose.",
    bio: "Moss turns up with a blank slate and a belt full of odd tools, ready to become whatever hob you need. You choose the work, write the instructions and decide which tools go in his satchel. He learns your ways quickly and never complains about an unusual job.",
    trait: "Ready to learn your ways.",
  },
  {
    id: "clover",
    name: "Clover",
    role: "Daily Brief",
    avatar: "portrait-clover",
    portrait: "scene-clover",
    summary: "Reads the day and tells you what needs your attention.",
    bio: "Clover is the newest hob in the workshop, and she can hardly sit still. She’s up before anyone else with the day’s notes in her satchel, telling you what needs your attention and where to begin. She’s quick, curious and raring to go at whatever you hand her next.",
    trait: "First up, last to tire.",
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
