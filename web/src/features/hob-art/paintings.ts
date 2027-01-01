import type { hobStarters } from "../../lib/hobStarters";
// Imported, so a build without them fails.
import brackenScene from "/hob/scene-bracken.webp";
import researcherScene from "/hob/scene-researcher.webp";
import writerScene from "/hob/scene-writer.webp";
import watchkeeperScene from "/hob/scene-watchkeeper.webp";
import reviewerScene from "/hob/scene-reviewer.webp";
import engineerScene from "/hob/scene-engineer.webp";
import cloverScene from "/hob/scene-clover.webp";
import customScene from "/hob/scene-custom.webp";

export interface Painting { src?: string; tint: "green" | "peach" | "blue" }

type Painted = Required<Painting>;
const bracken: Painted = { src: brackenScene, tint: "green" };
const hazel: Painted = { src: researcherScene, tint: "peach" };
const quill: Painted = { src: writerScene, tint: "blue" };
export const customPainting: Painted = { src: customScene, tint: "peach" };

/** The painting on each starter's card. */
export const starterPaintings: Record<(typeof hobStarters)[number]["name"], Painted> = {
  "Researcher": hazel,
  "Daily Brief": { src: cloverScene, tint: "peach" },
  "Report Writer": quill,
  "Watchkeeper": { src: watchkeeperScene, tint: "peach" },
  "Code Reviewer": { src: reviewerScene, tint: "peach" },
  "Code Engineer": { src: engineerScene, tint: "peach" },
};

// Only the family are painted; the rest keep their small face.
const PAINTINGS: readonly Painting[] = [
  bracken, hazel, quill,
  { tint: "peach" }, { tint: "blue" }, { tint: "green" }, { tint: "blue" }, { tint: "peach" }, { tint: "blue" }, { tint: "peach" },
];

export const painting = (slot: number) => PAINTINGS[slot % PAINTINGS.length];
