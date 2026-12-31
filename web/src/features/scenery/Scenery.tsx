import { useLayoutEffect, type CSSProperties, type ReactNode } from "react";
import { farTrees, grass, litGrass, stars, twinklingStars } from "./landscape";
import { useScenerySettings } from "./scenerySettings";
import { sceneAt } from "./sky";
import "./scenery.css";

const MINUTE = 60_000;
const CLOUD = "M-120 26c-22 0-22-30 4-32 4-26 44-34 60-12 16-34 76-30 84 6 30-12 58 4 52 24 22 0 22 14 4 14z";
const smoke = [0, 1, 2, 3, 4, 5];
const fireflies = [[760, 690], [840, 640], [912, 700], [1130, 690], [1220, 640], [1310, 690], [690, 660], [1080, 720]];

const zone = () => Intl.DateTimeFormat().resolvedOptions().timeZone ?? "";

/** Early afternoon, for people who turn the clock off. */
function middayToday() {
  const now = new Date();
  now.setHours(13, 0, 0, 0);
  return now;
}

const startedAt = (seconds: number): CSSProperties => ({ animationDelay: `${-seconds}s` });

function Layer({ className = "", children }: { className?: string; children: ReactNode }) {
  return <svg className={className} viewBox="0 0 1440 900" preserveAspectRatio="xMidYMid slice">{children}</svg>;
}

function Tree({ x, y, size, tone, sway }: { x: number; y: number; size: number; tone: "far-tree" | "tree" | "grass"; sway?: number }) {
  return <g transform={`translate(${x} ${y}) scale(${size})`}>
    <ellipse cx="-10" cy="2" rx="36" ry="6" fill="#0c1c22" opacity=".22" />
    <g className={sway === undefined ? undefined : "sway"} style={sway === undefined ? undefined : startedAt(sway)}>
      <path d="M-4 0V-30h8V0z" fill="#3b3a35" />
      <path d="M0-104c26 0 38 24 32 42 14 18-2 42-32 42s-46-24-32-42c-6-18 6-42 32-42z" fill={`var(--${tone})`} />
      <path d="M4-103c22 3 33 25 28 41 14 18-2 42-30 42 18-16 22-54 2-83z" fill={`var(--${tone}-lit)`} />
    </g>
  </g>;
}

function Clouds({ className, at, children }: { className: string; at: [x: number, y: number, size: number][]; children?: ReactNode }) {
  return <Layer className={className}>
    {at.map(([x, y, size]) => <path key={x} d={CLOUD} transform={`translate(${x} ${y}) scale(${size})`} fill="var(--cloud)" opacity=".55" />)}
    {children}
  </Layer>;
}

function Sky() {
  return <Layer>
    <defs>
      <linearGradient id="scene-sky" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0" stopColor="var(--sky-top)" /><stop offset=".38" stopColor="var(--sky-middle)" /><stop offset=".62" stopColor="var(--sky-low)" />
      </linearGradient>
      <radialGradient id="scene-halo"><stop offset="0" stopColor="var(--halo)" stopOpacity=".75" /><stop offset="1" stopColor="var(--halo)" stopOpacity="0" /></radialGradient>
    </defs>
    <rect width="1440" height="900" fill="url(#scene-sky)" />
    <g fill="#fff" opacity="var(--stars)">
      {stars.map(([x, y, r, opacity]) => <circle key={`${x},${y}`} cx={x} cy={y} r={r} opacity={opacity} />)}
      {twinklingStars.map(([x, y, r, opacity], i) => <circle key={x} className="twinkle" style={startedAt(i)} cx={x} cy={y} r={r} opacity={opacity} />)}
    </g>
    <g className="disc">
      <circle r="276" fill="url(#scene-halo)" />
      <circle r="46" fill="var(--disc)" />
      <g opacity="var(--moon)" fill="#d9d6c2"><circle cx="-14" cy="-10" r="10" /><circle cx="14" cy="14" r="6" /><circle cx="18" cy="-10" r="4" /></g>
    </g>
  </Layer>;
}

function Land() {
  return <Layer>
    <defs><linearGradient id="scene-field" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stopColor="var(--field-top)" /><stop offset="1" stopColor="var(--field-low)" /></linearGradient></defs>
    <path fill="var(--hill-far)" d="M0 470C120 400 230 420 330 440S520 350 680 400s210 50 320 0 250-40 440 40V900H0z" />
    <path fill="var(--hill-middle)" d="M0 530c150-60 280-30 420-10s250-80 420-40 220 60 600-30v450H0z" />
    <path fill="var(--hill-near)" d="M0 600c200-70 420-60 640 0s420 20 800-60v360H0z" />
    <path fill="var(--hill-lit)" d="M640 600c220 60 420 20 800-60v50c-300 80-560 110-800 10z" opacity=".7" />
    {farTrees.map(([x, y, size]) => <Tree key={x} x={x} y={y} size={size} tone="far-tree" />)}
    <path fill="url(#scene-field)" d="M0 700c240-110 460-90 700-40s460 20 740-60v300H0z" />
    {[0, 1, 2, 3, 4].map(i => <path key={i} fill="none" stroke="var(--furrow)" strokeWidth="3" opacity=".4" d={`M${60 + i * 70} 900C${200 + i * 62} 800 ${330 + i * 46} 720 ${470 + i * 30} 652`} />)}
    <path className="lane" fill="var(--path)" d="M1010 652c-10 40-70 60-130 100s-90 90-110 148h130c10-60 40-96 110-140s80-70 40-108z" />
  </Layer>;
}

function House() {
  return <g className="house" transform="translate(1010 652)">
    <ellipse cx="-20" cy="4" rx="170" ry="15" fill="#0c1c22" opacity=".25" />
    <g fill="var(--smoke)">{smoke.map(i => <circle key={i} className="puff" style={{ ...startedAt(i * 1.25), transform: `translate(${4 + i * 7}px, ${-10 - i * 26}px) scale(${0.6 + i * 0.32})`, opacity: 0.62 - i * 0.1 }} cx="80" cy="-178" r="11" />)}</g>
    <path d="M66-158h28v70H66z" fill="#7d756d" />
    <path d="M60-166h40v12H60z" fill="#978e84" />
    <path d="M-104-84H104V4H-104z" fill="var(--wall-right)" />
    <path d="M-104-84H-10V4h-94z" fill="var(--wall-left)" />
    <path d="M-128-76C-96-90-84-150-60-158H62c24 8 36 68 66 82-8 9-22 8-32 4H-96c-10 4-24 5-32-4z" fill="var(--roof-left)" />
    <path d="M20-158h42c24 8 36 68 66 82-8 9-22 8-32 4H40z" fill="var(--roof-right)" />
    <path d="M-16 4v-50a18 18 0 0 1 36 0V4z" fill="#5a3b2b" />
    <circle cx="12" cy="-20" r="2.5" fill="#e8c36a" />
    <path className="flicker" style={startedAt(0.6)} d="M-78-54h36v30h-36z" fill="var(--window)" />
    <path className="flicker" style={startedAt(2.1)} d="M44-54h36v30H44z" fill="var(--window-early)" />
    <clipPath id="scene-window"><path d="M44-54h36v30H44z" /></clipPath>
    <g clipPath="url(#scene-window)"><g className="walker" fill="#5a3b2b"><path d="M50-22v-10q0-8 7-8t7 8v10z" /><path d="M49-39q4-14 16-12-4 4-2 12z" /></g></g>
    <path className="flicker" style={startedAt(1.3)} d="M-14-112a16 14 0 0 1 32 0v14h-32z" fill="var(--window-late)" />
    <path stroke="#5a3b2b" strokeWidth="3" fill="none" d="M44-54h36v30H44zM62-54v30M-78-54h36v30h-36zM-60-54v30M-14-112a16 14 0 0 1 32 0v14h-32zM2-126v28" />
    <g transform="translate(-29 -50)"><g className="lantern">
      <circle cy="17" r="30" fill="url(#scene-glow)" opacity="var(--glow)" />
      <path d="M0 0v9" stroke="#3b2a20" strokeWidth="2" />
      <path d="M-5 9h10l2 13H-7z" fill="var(--lantern)" stroke="#3b2a20" strokeWidth="2" />
    </g></g>
  </g>;
}

function Garden() {
  return <Layer>
    <defs><radialGradient id="scene-glow"><stop offset="0" stopColor="#ffcf6b" stopOpacity=".85" /><stop offset="1" stopColor="#ffcf6b" stopOpacity="0" /></radialGradient></defs>
    <House />
    <Tree x={1190} y={660} size={1.25} tone="tree" sway={1} />
    <Tree x={1262} y={672} size={0.95} tone="tree" sway={2.4} />
    <Tree x={822} y={668} size={0.85} tone="tree" sway={3.3} />
    <g fill="#ffe58a" opacity="var(--fireflies)">{fireflies.map(([x, y], i) => <circle key={x} className="firefly" style={startedAt(i * 0.8)} cx={x} cy={y} r="3" />)}</g>
  </Layer>;
}

function Verge() {
  return <Layer>
    <defs><linearGradient id="scene-verge" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stopColor="var(--verge-top)" /><stop offset="1" stopColor="var(--verge-low)" /></linearGradient></defs>
    <path fill="url(#scene-verge)" d="M0 800c200-60 420-10 640 30s500 10 800-50v120H0z" />
    <Tree x={1370} y={806} size={1.9} tone="grass" />
    <path fill="var(--grass)" d={grass} />
    <path fill="var(--grass-lit)" d={litGrass} />
  </Layer>;
}

/** The lane behind every page. It repaints itself each minute. */
export function Scenery() {
  const { followClock, moving } = useScenerySettings();
  useLayoutEffect(() => {
    const root = document.documentElement;
    const paint = () => {
      if (document.hidden) return;
      for (const [name, value] of Object.entries(sceneAt(followClock ? new Date() : middayToday(), zone()))) root.style.setProperty(name, value);
    };
    paint();
    const timer = setInterval(paint, MINUTE);
    document.addEventListener("visibilitychange", paint);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", paint);
    };
  }, [followClock]);
  return <div className={`hb-scenery${moving ? "" : " still"}`} aria-hidden="true">
    <Sky />
    <Clouds className="drift" at={[[250, 170, 1], [1290, 210, 0.85]]} />
    <Clouds className="drift slow" at={[[700, 110, 0.7], [-90, 250, 0.6]]}>
      <path d="M560 330q9-11 17 0q9-11 17 0M606 306q8-10 15 0q8-10 15 0M628 344q7-9 14 0q7-9 14 0" fill="none" stroke="#2b3b46" strokeWidth="3" strokeLinecap="round" opacity="var(--birds)" />
    </Clouds>
    <Land />
    <Garden />
    <Verge />
  </div>;
}
