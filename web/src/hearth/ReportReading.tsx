import { useId } from "react";
import { Markdown } from "../components/Markdown";
import { Icon } from "./Icon";
import { plainText } from "./presentation";
import "./styles/reading.css";

interface ReportSections {
  request: string;
  findings: string;
  next: string;
  sample: boolean;
}

/** Reorder only the known three-section report template. Other Markdown
 * keeps its author’s order, including code fences and reference definitions. */
export function readReportSections(text: string, demo: boolean): ReportSections | undefined {
  const source = text.replace(/\r\n/g, "\n").trim();
  if (/^ {0,3}(?:`{3,}|~{3,}|\[[^\]\n]+\]:)/m.test(source)) return;
  const headings = [...source.matchAll(/^ {0,3}##[ \t]+(.+)$/gm)];
  const names = ["What you asked for", "What I found", "Next step"];
  if (headings.length !== names.length || headings.some((match, i) => match[1].trim() !== names[i])) return;

  const intro = source.slice(0, headings[0].index).trim();
  const sample = demo && intro === "This result was produced by the preview worker.";
  if (intro && !sample) return;
  const [request, findings, next] = headings.map((match, i) =>
    source.slice(match.index + match[0].length, headings[i+1]?.index).trim()
  );
  if (!request || !findings || !next) return;
  return { request, findings, next, sample };
}

/** A lead paragraph and two or more `##` headings read as numbered findings; code fences and reference definitions keep their Markdown. */
export function readFindings(text: string) {
  const source = text.replace(/\r\n/g, "\n").trim();
  if (/^ {0,3}(?:`{3,}|~{3,}|\[[^\]\n]+\]:)/m.test(source)) return;
  const headings = [...source.matchAll(/^ {0,3}##[ \t]+(.+?)[ \t#]*$/gm)];
  if (headings.length < 2) return;
  const findings = headings.map((match, i) => ({
    title: plainText(match[1]),
    body: source.slice(match.index + match[0].length, headings[i + 1]?.index).trim(),
  }));
  return { lead: source.slice(0, headings[0].index).trim(), findings };
}

export function ReportReading({ sections, text, demo, numbered = false }: { sections?: ReportSections; text: string; demo?: boolean; numbered?: boolean }) {
  const id = useId();
  sections ??= demo !== undefined ? readReportSections(text, demo) : undefined;
  const findings = !sections && numbered ? readFindings(text) : undefined;
  if (findings) return <div className="hb-reading hb-findings">
    {findings.lead && <div className="hb-report-lead"><Markdown>{findings.lead}</Markdown></div>}
    <ol className="hb-finding-list">{findings.findings.map((finding, i) => <li key={i} className="hb-finding">
      <span className="hb-finding-number" aria-hidden="true">{i + 1}</span>
      <div><h3>{finding.title}</h3>{finding.body && <Markdown>{finding.body}</Markdown>}</div>
    </li>)}</ol>
  </div>;
  if (!sections) return <div className="hb-reading"><Markdown>{text}</Markdown></div>;

  return <div className="hb-reading hb-report-sections">
    <section aria-labelledby={`${id}-findings`}><h3 id={`${id}-findings`}>Findings</h3><Markdown>{sections.findings}</Markdown></section>
    <section className="hb-report-next" aria-labelledby={`${id}-next`}><h3 id={`${id}-next`}><Icon name="arrow" size={16}/> Next step</h3><Markdown>{sections.next}</Markdown></section>
    <details className="hb-report-context">
      <summary><Icon name="chevron" size={16}/> Original request</summary>
      <Markdown>{sections.request}</Markdown>
    </details>
  </div>;
}
