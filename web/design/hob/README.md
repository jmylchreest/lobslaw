# Hob: the Hearth workspace studies

These offline prototypes record the design exploration. See [Try the Hearth](../../HEARTH.md) for the chat-first implementation and the runnable workshop.

## Current direction · The Hearth with a work log

**[Open the revised Hearth](index.html)** or [compare the original](hearth.html). Keep the light paper, illustrated plates and simple team overview. Each hob now opens the piece of work behind its status. Pip can be **resting** while the summary is **completed**: one label describes the teammate, the other the assignment.

The [Grok Bot examples](https://grok.com/product/bot) show a named teammate handing off a specific job and bringing back a result that can be inspected. Bracken’s brief links to Fern’s date check and Pip’s finished summary. [Kiro Crew](https://kiro.dev/crew/) shows a short status beside each session, then the steps and decision inside the selected run. Hob uses that hierarchy in its Work log; the character art and limited motion stay on the Hearth. The log is a local fixture, not a new service.

**Try it:** Open Bracken’s *Morning brief* and follow the date check to Fern. Inspect the exact read and choose **Approve once** or **Deny**. The record, Review desk and Hearth all reflect that decision. Open Pip’s *Planting summary* to read the result without scrolling through chat. Use **Message Pip** if you have a follow-up.

## Study II · The Woodland Post

[Desktop map](previews/post-atlas.png) · [Phone map](previews/post-mobile.png)

Open **[the Woodland Post](post.html)**. The cast is the same, but the home screen is the route of a piece of work. Choose Bracken at the gatehouse, follow his handoff to Fern at the orchard, then inspect the exact read she needs. Approve once to see the queue receipt. At the fireside, unfold Pip’s delivered report. **New assignment** posts a local sample job to any station. Reload to reset.

The public [Grok Bot examples](https://x.ai/bot) show named teammates passing work to one another, bringing back a concrete deliverable and pausing for approval. Its [product guide](https://docs.x.ai/grok-bot) describes chat as its main interface. The Post takes the handoff as its starting point: a trail between colleagues on the map, a letter addressed to the person who can act, and postmarks you can revisit. “Use station list” offers the same destinations without requiring spatial navigation.

**Review question:** follow the morning brief once, then try to find the waiting decision again. Does the route help you remember *who owns the next step*? If the map is memorable but slow on repeat visits, keep it for team context and make the sorting list the everyday view.

## Study I · The Hearth

**Recommendation:** make opening Hob feel like coming back to a small woodland workshop. In one glance you should be able to spot the hob waiting for you, recognise the others, and understand what changed. Put the character in the portraits, the place names and the lettering. Keep the verbs ordinary: **Read request**, **Approve once**, **Deny**, **Send**, **Stop**.

## Review it

Open **[hearth.html](hearth.html)** in a browser from a checkout. The study works offline, including the sound preview. No node, login, package install or build is required. If you prefer a URL, from the repo root run `python3 -m http.server 4175 --bind 127.0.0.1 --directory web/design/hob` and open `http://127.0.0.1:4175/hearth.html`. The example team, messages and decisions are fixtures; refresh to reset them.

[Desktop Hearth](previews/hearth.png) · [Phone Hearth](previews/hearth-mobile.png) · [Conversation](previews/conversation.png) · [Task review](previews/review.png) · [Character study](previews/field-guide.png)

![Hob home: Fern has a decision waiting, Bracken is working, and Pip rests by the fire.](previews/hearth.png)

**A three-minute walkthrough**

1. Start at the Hearth. Before clicking, can you name who needs you and why? Open **Review request**, inspect the exact operation and approve once. Return home: Fern is **queued**, not finished. Try **Deny** after resetting the sample.
2. Choose **Ask Bracken for a briefing**. The question is a draft you can edit. Open a different hob and come back: each conversation has its own draft. On a phone the three illustrated plates become compact rows.
3. In **Field guide**, give Fern a clay shirt. Switch from working to resting: the sleeves change pose but retain their dye; the cap, skin and fire retain their own colours. Try a completion first silently, then with the call enabled. Field guide is a review tool; it needn’t occupy permanent product navigation.

## Why change the layout?

These are findings from the current React routes and components, not measured user-research results.

| Today | Effect on a common task | Design response |
|---|---|---|
| [`App.tsx`](../../src/App.tsx) puts the team and latest lines in a persistent sidebar. [`Company.tsx`](../../src/routes/Company.tsx) repeats the roster with coordinator, remit, reporting edges, work state and result, alongside a ledger. | To find one waiting colleague you scan the team twice and interpret several kinds of detail. | Give the team one home. One role, one named state and one useful line per hob. Open the room for the rest. Keep team switching in the masthead. |
| Home’s “Needs you” is built from **failed inbox items**. A chat question lives in the room, task decisions under `/approvals`, and content reviews under `/learned`. | A task that failed yesterday can appear more urgent than a decision blocking work now. | A single attention strip links to the right kind of review. Failures stay visible as failures; they do not become permission requests. |
| [`BotRoom.tsx`](../../src/routes/BotRoom.tsx) already interleaves messages, received work and outgoing handoffs. Settings replaces the conversation and hides its composer. | The timeline explains delegation well, but checking a remit or routine interrupts the conversation. | Keep one chronological thread. Give profile, tools, routines and memory a labelled secondary panel. Restore the draft, position and focus on return. |
| Geometric faces in [`Mascot.tsx`](../../src/components/Mascot.tsx) use hue and a working flag. [`theme.ts`](../../src/theme.ts) spaces colours across the roster; adding a colleague can change an existing slot. | A team member’s appearance can drift; colour is being asked to carry both identity and activity. | Stable wardrobe for **who**; pose plus short text for **what**. The same hob looks like itself in the room, roster and notifications. |
| The shell polls recent activity every 8s; the desk polls a second, differently sized feed on the same cadence. The two surfaces derive “working” differently. | Duplicate calls can also produce two different answers about the same hob. | Introduce one shared team snapshot and a tested state selector; retain session-local updates for live turns. Share paged approval/review loads where possible. |

## The proposed product, screen by screen

| Destination | First thing to see/do | Secondary information and boundary |
|---|---|---|
| **Welcome & sign-in** | Cottage mark, “Welcome to Hob”, existing one-time code field. | Keep token alternative, retry, expired-code and offline paths. Keep real command names in help until the corresponding binaries change. |
| **Hearth** `/` | Current team → decision that needs attention → one team roster → recent work. If nothing needs attention, a quiet all-clear and a briefing link. | Compact art when many people need decisions. Show up to three actionable items then “View requests”. A new team gets “Add a hob”; no coordinator means no briefing shortcut. The existing owner-only team rename and create/switch controls go in the team menu. |
| **A hob’s conversation** `/bots/:botId` | Name, role and status; unified timeline; one composer. A handoff says “Bracken → Fern” and opens the recipient. | Drafts, attachments, send/stop, live confirmations, reconnect and history retain their existing behaviour. Keep transcript, receipts, full unshortened text and retry actions in reach. Use a “New reply” affordance if the reader has scrolled back. `/coordinator` and `?brief=1` still work; navigation never sends. |
| **Profile & settings** in the room | One-line remit and who this hob can hand work to. | Separate role/instructions, tools and colleagues, routines, and memory into disclosures. Keep revision checks and the coordinator’s special rules. Desktop panel; dedicated mobile subview with a clear return to conversation. |
| **Add a hob** `/bots/new` | Name, role, preview, then standing brief. Read back the team and immutable ID before creation. | Suggest an editable ID until create; respect existing validation. Be explicit that an empty tool list means **all available tools**. Lead to the new room and a first message. An appearance choice is optional, never a prerequisite for work. |
| **Review desk** | Three labelled source groups: **Conversation questions**, **Task permissions**, **Learned proposals**. Each row names the actor, request, and next step. | A chat question takes you to its live prompt. Keep `/approvals` and `/approvals/:taskId` for task records: exact operation/resource, scope, budget and evidence precede the decision. Keep `/learned` for inspecting text/files and revisions before activating learned content. Never share a generic “approve everything” action. |
| **Workspace menu** | Switch team, add a hob, preferences, install/notification controls, node information. | `/config` stays a read-only allowlisted view with the unauthenticated-gateway warning. Keep “this device” distinct from team-wide settings. Owner and capability checks still decide what appears. |
| **Single-assistant node** | With `compute-teams` disabled, open directly into one conversation, with one portrait and the same composer. | Keep learned reviews reachable. No phantom roster, team switcher or new-hob action. Compute unavailable and discovery errors get plain explanations and retry controls. |

**Scope matters on the Hearth.** Filter by the selected team and authorised actor before showing a request or badge. Learned proposals are policy-filtered, not necessarily team-owned: show them under a separately labelled “Available to you” link if ownership is unknown. The activity feed is bounded, task lists are paginated, and chat confirmations may only be known for sessions this browser has seen. Don’t advertise a global total or an all-clear from partial, loading or failed data. Start with links and known items; a trustworthy all-team counter would need a scoped server summary. Old deep links and push destinations must still land on their exact records.

**Scale:** the three-person study uses portrait plates. Above six team members, default to compact rows with name search and state filters; keep the next decision visible above them. Keep reading order stable on refresh. For an empty ledger show “No work yet”; for a failed refresh keep the last known entries with a last-updated time and retry. These are different states.

## Artwork and identity

The uploads are nine transparent PNGs: eight 1254 × 1254 illustrations and one 1774 × 887 wordmark. They are single flattened images with different transparent margins, not animation frames or separable costumes. Asset numbers below match the uploaded filename suffixes.

| Art | Recommended job | Where it breaks down |
|---|---|---|
| 1 · Dreaming by the hearth | Resting **and available**; tiny breathing movement on arrival. | Never use this for disabled, offline or unknown. |
| 2 · Pixel hob | Tiny-avatar candidate for dense lists; test against a simplified cottage at 16/24px. | Keep pixel art out of large watercolour plates. |
| 3 · Curious hob | Waiting for a person. Keep the question mark and an explicit reason. | A generic system error isn’t a question. |
| 4 · Smiling head | Neutral portrait for profile, queued and short replies. | No visible shirt: pair small crops with a name and a stitched colour edge. |
| 5 · Bindle, bee and door | Setting off to work or making a handoff. The mock uses it for working. | Could read as “leaving”. Test it; commission a desk/tool pose for sustained work if needed. |
| 6 · Squirrel on a hand | A welcoming visitor on the Hearth and in onboarding. | One pose is insufficient for a full squirrel agent. |
| 7 · Hob with key | A brief “result ready” portrait in the study. | A key can suggest granting authority. Test comprehension; reserve it for sign-in/unlocked if ambiguous and commission a finished scroll for completion. |
| 8 · Mossy flame **hob** | Primary wordmark on a light ground. | Too wide and detailed for the tab icon. |
| 9 · Charcoal cottage | Workspace mark, loading/sign-in, app-icon starting point. | Simplify the flame and test safe-zone crops for favicons and maskable PWA icons. |

**One cast first.** Use the watercolour Hob as the common body; “writer”, “creator” or “coordinator” is the job, independent of appearance. In the study Bracken wears moss, Fern clay and Pip indigo. All four posed scenes have three actual garment variants. They use local masks and pigment selection rather than tinting the whole picture. For a production master, ask the artist for transparent clothing masks, consistent head scale and baselines, and a separate prop layer. Add a second creature only when it has a neutral, active, resting and waiting pose that reads equally well.

For v1 derive the wardrobe from immutable bot ID, independent of roster order; repeat dyes when necessary. Pair with display name, role and eventually a scarf/pin silhouette for colour-blind users or large teams. If users should *choose* a look that follows them across devices, add a versioned optional `appearance` to the bot record with the ID-derived look as a backward-compatible default. Don’t claim a locally chosen colour is team-wide. Use one resolver for the small portrait, full scene and public push icon. Missing image → named text and no layout jump.

**Lettering and palette.** The supplied **Moss and Ember Regular** is a colour TrueType face with Latin letters and spaces; it lacks digits and ordinary punctuation. The study uses the actual face for the fixed “The Hearth” title, baked to a small transparent image with a text equivalent. Use the supplied illustrated wordmark for “Hob”. Set names and section titles in a readable book serif, controls and prose in a local sans, and verbatim operations/IDs in monospace. No display face for a permission, price, timestamp or chat message.

| Role | Study token | Use |
|---|---|---|
| Paper / raised sheet | `#F8F6ED` / `#FDFBF4` | Warm reading surfaces, quiet rules, generous margins |
| Ink / secondary ink | `#293429` / `#586253` | Keep body copy readable without relying on pure black |
| Moss | `#354F38` | Primary action, selected navigation; a shape or underline accompanies colour |
| Ochre / rust | `#74481C` / `#924C32` | Attention / destructive actions, always with explicit wording |

Start with this daylight palette. Prototype a charcoal “after dusk” palette before replacing the current dark experience; check each transparent scene on both grounds. At narrow widths drop ornamental captions, turn portrait plates into rows, stack task detail ahead of any long secondary panel, and keep the composer clear of the soft keyboard. Aim for 44px touch targets, 4.5:1 text contrast, visible keyboard focus and legibility at 200% zoom. Images beside equivalent name/status text are decorative.

## What the hob is doing

Design a single `presentHob` selector used by home, room header and directory. It should return **availability**, **primary activity**, **attention items** and **last outcome** separately. A hob can be off duty and still have a historical failure or an unresolved request; one cute pose cannot model all three facts.

| What the app knows | Present to the user | Art/behaviour |
|---|---|---|
| Discovery unavailable, refresh failed or chat reconnecting | “Status unknown”, “Last updated…” or “Reconnecting — reply continues on server” | Static neutral portrait. Keep known tasks; no sleeping or success inference. |
| `!bot.enabled` | Off duty, regardless of queue length | Named muted portrait, no movement. Show outstanding decisions separately. |
| Active `ask`, task `waiting` | Needs approval + exact request type | Curious pose; review link. An `outcome_unknown` task gets **Outcome uncertain**, evidence and its own recovery path. |
| Busy chat without ask, inbox `claimed`, task `running`/`resuming` | Working; show the actual subject or “Writing a reply” | Walking pose with a small two-step movement, then still. |
| Inbox `pending` or task `ready`, nothing running | Queued; say when approval was saved | Neutral portrait and clock. Never play completion feedback on approval. |
| Successful reply or newly observed `done`/`completed` | Completed receipt on that item; optional short celebration | Key pose settles once. Return to current activity; keep the result in the timeline. |
| Enabled, fresh data, no known active or pending work | Resting · available for work | Sleeping by the hearth; a gentle breath, then still. |
| Failed, denied, expired, cancelled or interrupted item | Literal outcome, evidence and appropriate next step | Persistent text and distinct icon on the **item**. Don’t make a past failure the permanent face of the hob. |

When sources disagree, pending human decisions take priority over *known active work*, which takes priority over queued, then resting. Preserve availability and freshness separately, and keep the alternate work count. Don’t infer a decision from a description, or let a stale inbox record override a newer terminal record for the same task.

**Motion and sound.** Animate arrivals/state transitions, never every poll or every streamed token. Start with 1–2px shifts, two working steps, two slow breaths, one 600ms completion settle. Only animate visible cards. Honour `prefers-reduced-motion` and a quieter in-app setting; the static pose, text and receipt convey everything. Use a single polite status announcement per meaningful event.

The Field guide’s call is a synthesized two-note stand-in for a recorded wooden tap or soft hob hum. Production: default **off**, explicit preview and device preference; play once on a fresh, successful result a user is following. Deduplicate by turn/task ID across poll, navigation and reconnect; coalesce a burst of completions. Suppress on initial history, background tab/push, interruption, denial or unknown outcome. [`ChatSessions.tsx`](../../src/components/ChatSessions.tsx) dispatches `lobslaw:chat-completed` for *any terminal turn*, including recovery. A sound listener on that event alone would chirp on failure. Carry success and freshness into the feedback event instead.

## Delivery sequence

| Slice | Implementation | Ready to move on when… |
|---|---|---|
| **1. Prove the direction** (this review) | Walk through the illustrated and phone studies. Ask people who haven’t seen the art to identify working, resting, waiting and finished. Compare the lettered heading with a plain serif if readability suffers. | Someone can name the blocked hob and the proposed operation without instruction, and explain what approving will do. Decide the home density, key meaning and wardrobe policy. |
| **2. Foundations and visible rename** | Add design tokens and a `HobPortrait`/status adapter behind the existing mascot call sites. Ship sized, locally hosted public derivatives only. Rename shell, login, page title, install/update prompts, manifest display names, push copy and icon set to Hob; inventory screenshots and user docs. Keep manifest `id`, route URLs, API identifiers, push bindings and storage keys stable for existing installs. | A returning installed app, deep link, sign-in and signed notification still work. No private response enters the service worker cache. Test both small and maskable icons. |
| **3. Hearth and rooms** | Share team/roster/activity loading between [`App`](../../src/App.tsx) and [`Company`](../../src/routes/Company.tsx); add the presentation selector. Build the attention strip, single roster and recent work. Recompose [`BotRoom`](../../src/routes/BotRoom.tsx) around existing chat/session/upload providers, then the add-hob and settings flows. | Empty, one, many and cross-team fixtures work. Single-assistant and no-compute nodes still open correctly. A draft, upload and running reply survive switching rooms. |
| **4. Reviews and utilities** | Add grouped entry points onto the existing task and learned-review screens. Retain revision handling, pagination, budget extensions, verbatim operation, evidence, uncertain-outcome acknowledgement and inspect-before-activation. Style profile, read-only config, auth and preferences. | A chat confirmation cannot authorise a task or activate learned content. Paging or losing access never invents a zero count. Decision conflicts ask for a refresh. |
| **5. Polish and release** | Add motion/sound after the selector is reliable; test precise event timing. Regenerate icon derivatives, update [`BRAND.md`](../../BRAND.md), measure first-load bytes, and test daylight/after-dusk and touch/keyboard. Roll out by route or behind a shell switch until parity is demonstrated. | Run web typecheck/unit tests, production build and the existing [browser suites](../../tests) for UI, motion, approvals, learned reviews, attachments and PWA. Recheck 320px, 390px, desktop, reduced motion, 200% zoom, offline/reconnect, denied access and no audio device. |

**Asset delivery:** `make-art.py` rebuilds the checked-in review WebPs and display lettering with Pillow from the supplied folder (`python3 web/design/hob/make-art.py /tmp/hob` from repo root). The mockup itself has no dependency on that folder. Confirm redistribution rights before packaging font or masters. For the live app, import only approved sizes, lazy-load large scenes and keep test plates out of `web/public`: Vite embeds shipped assets into the Go binary. If WebPs or fonts must work offline, update the current PWA public-file allowlist deliberately. Never precache transcripts or operations alongside them.

## Decisions to make together

1. **How much illustration on a daily visit?** Recommend the illustrated Hearth for small teams and compact rows as the team grows. If the decision strip feels too far down on a phone, shorten the welcome panel before shrinking the decision itself.
2. **Family resemblance or different creatures?** Recommend one Hob family with stable shirts for release. Which job would benefit most from a second silhouette, beyond the shirt and name?
3. **Does the ending read correctly?** Try “Completed” in the guide with sound off. If the key says “permission granted” rather than “work delivered”, commission a result pose. Keep the sound opt-in either way.
