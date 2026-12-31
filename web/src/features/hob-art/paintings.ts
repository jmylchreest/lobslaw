import askClay from "../../../design/hob/art/ask-clay.webp";
import askIndigo from "../../../design/hob/art/ask-indigo.webp";
import keyClay from "../../../design/hob/art/key-clay.webp";
import key from "../../../design/hob/art/key.webp";
import type { hobStarters } from "../../hearth/hobStarters";
// Imported, so a build without them fails.
import fernWorking from "/hob/fern-working.webp";
import pipWorking from "/hob/pip-working.webp";

export interface Painting { src?: string; tint: "green" | "peach" | "blue" }

type Painted = Required<Painting>;
const bracken: Painted = { src: key, tint: "green" };
const fern: Painted = { src: fernWorking, tint: "peach" };
const pip: Painted = { src: pipWorking, tint: "blue" };

/** The painting on each starter's card. */
export const starterPaintings: Record<(typeof hobStarters)[number]["name"], Painted> = {
  "Researcher": { src: keyClay, tint: "peach" },
  "Daily Brief": bracken,
  "Report Writer": pip,
  "Watchkeeper": { src: askIndigo, tint: "blue" },
  "Code Reviewer": fern,
  "Code Engineer": { src: askClay, tint: "peach" },
};

// Only the family are painted; the rest keep their small face.
const PAINTINGS: readonly Painting[] = [
  bracken, fern, pip,
  { tint: "peach" }, { tint: "blue" }, { tint: "green" }, { tint: "blue" }, { tint: "peach" }, { tint: "blue" }, { tint: "peach" },
];

export const painting = (slot: number) => PAINTINGS[slot % PAINTINGS.length];
