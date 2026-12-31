import { useId } from "react";
import { Markdown } from "../../components/Markdown";
import { Icon } from "../../ui/icon";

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

export function ReportReading({ sections, text, demo }: { sections?: ReportSections; text: string; demo?: boolean }) {
  const id = useId();
  sections ??= demo !== undefined ? readReportSections(text, demo) : undefined;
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
