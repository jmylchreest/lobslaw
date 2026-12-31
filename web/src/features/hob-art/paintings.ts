import askClay from "../../../design/hob/art/ask-clay.webp";
import askIndigo from "../../../design/hob/art/ask-indigo.webp";
import keyClay from "../../../design/hob/art/key-clay.webp";
import key from "../../../design/hob/art/key.webp";

export interface Painting { src?: string; tint: "green" | "peach" | "blue" }

type Painted = Required<Painting>;
const bracken: Painted = { src: key, tint: "green" };
const fern: Painted = { src: "/hob/fern-working.webp", tint: "peach" };
const pip: Painted = { src: "/hob/pip-working.webp", tint: "blue" };

/** The painting on each starter's card, in their listed order. */
export const starterPaintings: readonly Painted[] = [
  { src: keyClay, tint: "peach" }, bracken, pip, { src: askIndigo, tint: "blue" }, fern, { src: askClay, tint: "peach" },
];

// Only the family are painted; the rest keep their small face.
const PAINTINGS: readonly Painting[] = [
  bracken, fern, pip,
  { tint: "peach" }, { tint: "blue" }, { tint: "green" }, { tint: "blue" }, { tint: "peach" }, { tint: "blue" }, { tint: "peach" },
];

export const painting = (slot: number) => PAINTINGS[slot % PAINTINGS.length];
