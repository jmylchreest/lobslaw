const paths = {
  chat: "M20 16.5V7a3 3 0 0 0-3-3H6a3 3 0 0 0-3 3v8a3 3 0 0 0 3 3h10l4 3v-4.5z M7 9h9m-9 4h6",
  inbox: "M5 4h14l3 9v5a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2v-5l3-9z M2 13h5l2 3h6l2-3h5",
  hobs: "M14 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2 M17 15a4 4 0 0 1 5 4v2 M16 3a4 4 0 0 1 0 8 M12 7a4 4 0 1 1-8 0 4 4 0 0 1 8 0z",
  files: "M8 7H5a2 2 0 0 0-2 2v11a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-2 M10 2h6l5 5v9a2 2 0 0 1-2 2h-9a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2z M16 2v5h5",
  clock: "M22 12a10 10 0 1 1-20 0 10 10 0 0 1 20 0z M12 6v6l4 2",
  settings: "M10 2h4l.6 2.8 2 .9 2.6-1.4 2.5 2.5-1.4 2.6.9 2L24 12v3l-2.8.6-.9 2 1.4 2.6-2.5 2.5-2.6-1.4-2 .9L14 25h-4l-.6-2.8-2-.9-2.6 1.4-2.5-2.5 1.4-2.6-.9-2L0 15v-3l2.8-.6.9-2-1.4-2.6 2.5-2.5 2.6 1.4 2-.9L10 2z M15 13.5a3 3 0 1 1-6 0 3 3 0 0 1 6 0z",
  pulse: "M2 12h4l3-8 4 16 3-8h6",
  working: "M12 2v4m0 12v4M2 12h4m12 0h4M5 5l3 3m8 8 3 3M5 19l3-3m8-8 3-3",
  question: "M9 9a3 3 0 1 1 4 2.8c-.7.3-1 1-1 2.2m0 3h.01 M22 12a10 10 0 1 1-20 0 10 10 0 0 1 20 0z",
  book: "M12 5v16M2 4h5a5 5 0 0 1 5 4 5 5 0 0 1 5-4h5v14h-5a5 5 0 0 0-5 3 5 5 0 0 0-5-3H2z",
  sound: "M3 9v6h4l5 4V5L7 9H3z M16 9a5 5 0 0 1 0 6 M19 6a9 9 0 0 1 0 12",
  mail: "M3 5h18v14H3z M3 6l9 7 9-7",
  archive: "M3 3h18v4H3z M5 7v13h14V7 M10 11h4",
  restore: "M3 3h18v4H3z M5 7v13h14V7 M9 14l3-3 3 3m-3-3v6",
  download: "M12 2v13m-4-4 4 4 4-4M4 15v5h16v-5",
  more: "M4 12h.01M12 12h.01M20 12h.01",
  arrow: "M4 12h15m-6-6 6 6-6 6",
  arrowUpRight: "M6 18 18 6M6 6h12v12",
  back: "M20 12H5m6-6-6 6 6 6",
  chevron: "M9 6l6 6-6 6",
  check: "M4 12l5 5L20 6",
  plus: "M12 5v14M5 12h14",
  close: "M6 6l12 12M18 6 6 18",
  globe: "M22 12a10 10 0 1 1-20 0 10 10 0 0 1 20 0z M2 12h20 M12 2a15 15 0 0 1 0 20 M12 2a15 15 0 0 0 0 20",
  lock: "M5 11h14v10H5z M8 11V7a4 4 0 0 1 8 0v4",
  search: "M18 11a7 7 0 1 1-14 0 7 7 0 0 1 14 0z M20 20l-3.9-3.9",
  signOut: "M14 4h4a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-4 M9 16l-4-4 4-4 M5 12h11",
  share:"M8 11l8-5m-8 7 8 5M8 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0z M22 4a3 3 0 1 1-6 0 3 3 0 0 1 6 0z M22 20a3 3 0 1 1-6 0 3 3 0 0 1 6 0z",
} as const;
export type IconName = keyof typeof paths;
export function Icon({name,size=18}:{name:IconName;size?:number}) {
  return <svg className="hb-icon" viewBox={name === "settings" ? "-1 0 26 27" : "0 0 24 24"} width={size} height={size} fill="none" stroke="currentColor" strokeWidth={name==="more"?3:1.8} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d={paths[name]}/></svg>;
}
