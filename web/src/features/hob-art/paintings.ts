import askClay from "../../../design/hob/art/ask-clay.webp";
import askIndigo from "../../../design/hob/art/ask-indigo.webp";
import ask from "../../../design/hob/art/ask.webp";
import keyClay from "../../../design/hob/art/key-clay.webp";
import keyIndigo from "../../../design/hob/art/key-indigo.webp";
import key from "../../../design/hob/art/key.webp";
import workClay from "../../../design/hob/art/work-clay.webp";
import workIndigo from "../../../design/hob/art/work-indigo.webp";

export interface Painting { src: string; tint: "green" | "peach" | "blue" }

// One per portrait slot: Bracken, Fern, Pip, then the rest.
const PAINTINGS: readonly Painting[] = [
  { src: key, tint: "green" },
  { src: "/hob/fern-working.webp", tint: "peach" },
  { src: "/hob/pip-working.webp", tint: "blue" },
  { src: keyClay, tint: "peach" },
  { src: askIndigo, tint: "blue" },
  { src: ask, tint: "green" },
  { src: keyIndigo, tint: "blue" },
  { src: askClay, tint: "peach" },
  { src: workIndigo, tint: "blue" },
  { src: workClay, tint: "peach" },
];

export const painting = (slot: number) => PAINTINGS[slot % PAINTINGS.length];
