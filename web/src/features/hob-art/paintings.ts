import key from "../../../design/hob/art/key.webp";

export interface Painting { src?: string; tint: "green" | "peach" | "blue" }

// Only the family are painted; the rest keep their small face.
const PAINTINGS: readonly Painting[] = [
  { src: key, tint: "green" },
  { src: "/hob/fern-working.webp", tint: "peach" },
  { src: "/hob/pip-working.webp", tint: "blue" },
  { tint: "peach" }, { tint: "blue" }, { tint: "green" }, { tint: "blue" }, { tint: "peach" }, { tint: "blue" }, { tint: "peach" },
];

export const painting = (slot: number) => PAINTINGS[slot % PAINTINGS.length];
