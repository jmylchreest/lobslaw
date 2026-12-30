type Shades = readonly [night: string, dusk: string, day: string];

const shades = {
  "sky-top": ["#14243f", "#88a4cc", "#5fa9d6"],
  "sky-middle": ["#2b4468", "#c79db0", "#a9d5ea"],
  "sky-low": ["#5d7493", "#ffc48f", "#e9f4ee"],
  halo: ["#dfe9ff", "#ffe2a8", "#fff7d0"],
  disc: ["#f6f3e2", "#fff3cf", "#fffbe6"],
  cloud: ["#2b4468", "#fff4ee", "#ffffff"],
  "hill-far": ["#3d5474", "#a88fae", "#a9c6d4"],
  "hill-middle": ["#31486a", "#8a7c9f", "#86b0bd"],
  "hill-near": ["#24405a", "#5f7f7a", "#6da08a"],
  "hill-lit": ["#34546c", "#8aa07f", "#9ac29a"],
  "far-tree": ["#1c3348", "#3e6163", "#4a8571"],
  "far-tree-lit": ["#2f4d62", "#7f9a78", "#7fb183"],
  "field-top": ["#2f5259", "#7d9a5e", "#a5c46c"],
  "field-low": ["#1f3d49", "#4f7650", "#6f9f58"],
  furrow: ["#6f8f8f", "#cddb9a", "#e4efb4"],
  path: ["#5f7376", "#d9c08e", "#ead9ac"],
  "verge-top": ["#1b3541", "#3c6249", "#5a9258"],
  "verge-low": ["#122733", "#25473b", "#397347"],
  tree: ["#17303c", "#2f5a4a", "#3d7a50"],
  "tree-lit": ["#2a4a52", "#5c8a5b", "#77ab62"],
  grass: ["#0c1d28", "#16332f", "#245b3f"],
  "grass-lit": ["#102632", "#1d3f37", "#2d6a47"],
  "wall-lit": ["#8d8c98", "#f3e3cb", "#fdf4e3"],
  "wall-shade": ["#5d6379", "#c9b3a4", "#d8d0c6"],
  "roof-lit": ["#5a4c55", "#a56b48", "#c08154"],
  "roof-shade": ["#3f3845", "#7c5340", "#9a6446"],
  window: ["#ffd873", "#ffd873", "#6f9fb8"],
  smoke: ["#93a3ba", "#fff4ea", "#ffffff"],
  lantern: ["#ffd873", "#ffdf90", "#e9dcc0"],
} satisfies Record<string, Shades>;
type Shade = keyof typeof shades;

/** Rough latitudes, good enough to place sunrise. */
const latitudes: Record<string, number> = { Europe: 50, America: 38, Asia: 30, Africa: 5, Atlantic: 45, Indian: -10, Australia: -33, Pacific: -20 };

const DAY = 24 * 60;
const TWILIGHT = 40;

const clamp = (value: number) => Math.max(0, Math.min(1, value));

function mix(from: string, to: string, amount: number) {
  const channel = (hex: string, at: number) => parseInt(hex.slice(at, at + 2), 16);
  return "#" + [1, 3, 5].map(at => Math.round(channel(from, at) * (1 - amount) + channel(to, at) * amount).toString(16).padStart(2, "0")).join("");
}

/** Sunrise and sunset in minutes after midnight, on the device's clock. */
export function sunTimes(now: Date, zone: string) {
  const latitude = latitudes[zone.split("/")[0]];
  if (latitude === undefined) return { rise: 6 * 60, set: 18 * 60 };
  const radians = Math.PI / 180, year = now.getFullYear();
  const day = Math.round((now.getTime() - new Date(year, 0, 0).getTime()) / 864e5);
  const tilt = 23.44 * radians * Math.sin(2 * Math.PI * (284 + day) / 365);
  const length = 2 * Math.acos(-Math.tan(latitude * radians) * Math.tan(tilt)) / radians / 15 * 60;
  // Summer time moves noon an hour later.
  const winterOffset = Math.max(new Date(year, 0, 1).getTimezoneOffset(), new Date(year, 6, 1).getTimezoneOffset());
  const noon = 725 + winterOffset - now.getTimezoneOffset();
  return { rise: noon - length / 2, set: noon + length / 2 };
}

/** From -1 at midnight, through 0 at sunrise and sunset, to 1 at noon. */
export function sunHeight(minutes: number, { rise, set }: { rise: number; set: number }) {
  const up = minutes >= rise && minutes < set;
  return up ? Math.sin(Math.PI * (minutes - rise) / (set - rise)) : -Math.sin(Math.PI * ((minutes - set + DAY) % DAY) / (DAY - set + rise));
}

export function shade(name: Shade, height: number) {
  const [night, dusk, day] = shades[name];
  return height < 0.06 ? mix(night, dusk, clamp((height + 0.16) / 0.22)) : mix(dusk, day, clamp((height - 0.06) / 0.34));
}

const NIGHT_INK = "#ffffff", DAY_INK = "#0f1a2b";

/** Steps the sky over the few minutes when neither ink reads. */
const readable = (height: number) => height > -0.045 && height < 0 ? (height < -0.0225 ? -0.045 : 0) : height;

export function skyAt(height: number) {
  const steady = readable(height);
  return {
    top: shade("sky-top", steady), middle: shade("sky-middle", steady), low: shade("sky-low", steady),
    ink: steady < 0 ? NIGHT_INK : DAY_INK,
  };
}

/** Every colour and position the landscape needs, as CSS variables. */
export function sceneAt(now: Date, zone: string): Record<string, string> {
  const minutes = now.getHours() * 60 + now.getMinutes(), sun = sunTimes(now, zone), height = sunHeight(minutes, sun);
  const names = Object.keys(shades) as Shade[];
  const scene: Record<string, string> = Object.fromEntries(names.map(name => ["--" + name, shade(name, height)]));
  const { top, middle, low, ink } = skyAt(height);

  const sunUp = minutes >= sun.rise - TWILIGHT && minutes < sun.set + TWILIGHT;
  const along = sunUp ? (minutes - sun.rise) / (sun.set - sun.rise) : ((minutes - sun.set - TWILIGHT + DAY) % DAY) / (DAY - 2 * TWILIGHT - sun.set + sun.rise);
  const x = Math.round(900 + 500 * (along > 0 ? along ** 0.6 : 2 * along)), y = Math.round(455 - 285 * Math.sin(Math.PI * along));
  const lightFromLeft = sunUp && x < 1000;
  const [litSide, shadeSide] = lightFromLeft ? ["left", "right"] : ["right", "left"];

  return {
    ...scene,
    "--sky-top": top, "--sky-middle": middle, "--sky-low": low, "--sky-ink": ink,
    "--disc-x": `${x}px`, "--disc-y": `${y}px`,
    [`--wall-${litSide}`]: scene["--wall-lit"], [`--wall-${shadeSide}`]: scene["--wall-shade"],
    [`--roof-${litSide}`]: scene["--roof-lit"], [`--roof-${shadeSide}`]: scene["--roof-shade"],
    "--window-early": shade("window", height - 0.08), "--window-late": shade("window", height + 0.05),
    "--moon": sunUp ? "0" : "1",
    "--stars": clamp((-height - 0.05) * 7).toFixed(2),
    "--birds": clamp((height - 0.1) * 5).toFixed(2),
    "--fireflies": clamp((-height - 0.05) * 8).toFixed(2),
    "--glow": clamp((0.08 - height) * 4).toFixed(2),
  };
}
