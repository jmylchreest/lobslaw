import { useState } from "react";
import { useSearchParams } from "react-router-dom";
import { FileCard } from "../../features/file-card";
import { useDesk } from "../../frame/DeskProvider";
import { botName, fileGroups, type FileQuery, type FileShow } from "../../lib/presentation";
import { PanelPage } from "../../templates/panel-page";
import { CardGrid } from "../../ui/card-grid";
import { KeepFocus } from "../../ui/keep-focus";
import { Pills } from "../../ui/pills";
import { SearchField } from "../../ui/search-field";
import { Section } from "../../ui/section";
import { SelectPill } from "../../ui/select-pill";
import { Toolbar } from "../../ui/toolbar";

const types = [{ value: "", label: "Any type" }, { value: "pdf", label: "PDF" }, { value: "csv", label: "CSV" }, { value: "md", label: "Markdown" }, { value: "note", label: "Note" }];
const sorts = [{ value: "newest", label: "Newest first" }, { value: "oldest", label: "Oldest first" }] as const;

export function Files() {
  const { state, team, bots } = useDesk();
  // Kept in the address, so Back returns to the same view.
  const [params, setParams] = useSearchParams();
  const asked = params.get("show");
  const show: FileShow = asked === "unread" || asked === "archived" ? asked : "all";
  const [search, setSearch] = useState("");
  const [format, setFormat] = useState("");
  const [chosen, setBot] = useState("");
  // Another team may not have the chosen hob.
  const bot = bots.some(b => b.id === chosen) ? chosen : "";
  const [sort, setSort] = useState<FileQuery["sort"]>("newest");
  const { groups, unread, total } = fileGroups(state, team?.id, { show, search, format, bot, sort });

  const filtered = search || format || bot;
  const empty = filtered ? "No files match those filters." : { all: "Everything here is archived.", unread: "Nothing unread.", archived: "Nothing archived." }[show];

  return <PanelPage title="Files"
    actions={<Pills<FileShow> label="Show" value={show} onChange={value => setParams(value === "all" ? {} : { show: value }, { replace: true })}
      options={[{ value: "all", label: "All" }, { value: "unread", label: "Unread", count: unread }, { value: "archived", label: "Archived" }]} />}
    empty={!groups.length && (total ? empty : "No work has been delivered yet.")}
    note="Reading something marks it read. Archiving hides it here. Files are kept, but the oldest archived notes are cleared once the list is full.">
    <Toolbar>
      <SearchField label="Search files" placeholder="Search titles and what’s inside them" value={search} onChange={setSearch} />
      <SelectPill label="Filter file type" options={types} value={format} onChange={setFormat} />
      <SelectPill label="Filter by hob" options={[{ value: "", label: "Any hob" }, ...bots.map(b => ({ value: b.id, label: b.display_name || b.id }))]} value={bot} onChange={setBot} />
      <SelectPill label="Sort files" options={sorts} value={sort} onChange={setSort} />
    </Toolbar>
    <KeepFocus>{groups.map(group => <Section key={group.title} title={group.title}>
      <CardGrid>{group.files.map(file => <FileCard key={file.key} file={file} hob={botName(bots, file.bot)} singleHob={bots.length === 1} />)}</CardGrid>
    </Section>)}</KeepFocus>
  </PanelPage>;
}
