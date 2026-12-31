# Console pages

How the Hob console in `web/src` is put together, and how to add a page. For what each page does, see the [workshop guide](../../web/HEARTH.md).

## Layout

| Folder | Holds | May use |
|---|---|---|
| `pages/` | One folder per page. A page reads the data and fills in a template | everything below |
| `templates/` | The page layouts: heading, actions, empty state, phone layout | `ui/` |
| `features/` | Parts that know about jobs, hobs, requests and files | `ui/` |
| `ui/` | Buttons, cards, fields, notices: parts that know nothing of Hob | nothing above |
| `lib/`, `hearth/` | Rules and data shapes | each other |
| `frame/` | The header, menu, chat panel and shared data around every page | all of it |

Change a template and every page that uses it changes with it.

`components/` and `routes/` are older: chat, sign in, and the console a node shows without the workshop. A hob's own chat keeps its own layout there. New pages go in the folders above.

## Templates

| Template | Use it for | Pages |
|---|---|---|
| `ScenePage` | Cards standing in the lane, under the house | Home, one job, Watch, Hobs, a hob, a request, Add a hob, Learned |
| `PanelPage` | One large panel of lists or forms | Jobs, New job, Files, Schedules, Requests, Settings |
| `ReaderPage` | A row of tools and one document | A report, a note, a shared report |
| `GatePage` | One card with no menu | Sign in, loading, page not found |

`PageLayout` sits inside the first three and draws the heading and actions.

## Add a page

1. Pick a template.
2. Add `pages/<name>/<Name>.tsx`. It returns that template and nothing around it:

   ```tsx
   import { useDesk } from "../../frame/DeskProvider";
   import { PanelPage } from "../../templates/panel-page";
   import { Row, RowList } from "../../ui/row-list";

   export function Notes() {
     const { state } = useDesk();
     const notes = Object.entries(state.notes ?? {});
     return <PanelPage title="Notes" empty={!notes.length && "No notes yet."}>
       <RowList>{notes.map(([id, text]) => <Row key={id} title={text} />)}</RowList>
     </PanelPage>;
   }
   ```

3. Import the page in `pages.tsx`, and add one entry to its list:

   ```tsx
   import { Notes } from "./pages/notes/Notes";

   { path: "/notes", title: "Notes", element: <Notes />, chat: () => undefined, menu: { icon: "files", label: "Notes" } },
   ```

The entry gives the page its address, its tab title, its place in the menu, **More** and search, and the chat beside it. `parent` keeps a section's tab lit for a page with no tab of its own. `Page` in `frame/page.ts` lists the rest.

Anything new to look at goes in its own folder under `ui/` or `features/`, with its styles and tests beside it.

## What the tests check

`web/src/pages/pageRules.test.ts` fails when:

- a page imports CSS, or writes `className`, `style`, `<h1>`, `<button>` or `<dialog>`
- a view of a page has no template, or more than one
- a page uses another page's parts
- a folder imports from one above it

The browser checks are one file per page or journey in `web/tests/hearth`. Run them all with `npm --prefix web run test:hearth`, or name the ones you want: `npm --prefix web run test:hearth -- jobs files`.
