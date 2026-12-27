# Dashboard 2 plan

Examined 2026-12-27 on v1.8.0 (`526d9e3d`): all 39 pages on desktop with sample data, 16 of them on a phone, eight in a copy of a working install, and the code behind them. This is the evidence and target for v1.11, items H1 to H16. No application code was changed while writing it.

## The short version

1. **38 menu entries become ten.** Channels are a filter on one kind of page, not five copies of it.
2. **Messages and Conversations have real defects**, not only a wrong highlight: number search needs the exact number, older messages cannot be reached, and people with the viewer role are refused.
3. **Everything can be connected from one field**, and agents sign in through the browser.
4. **The landing page's character comes inside**: large type, dark ink areas, the call.
5. **Controls that do little are finished or removed**: spacing, Test mode, counters that stop at 50.

## Screens

herald tokens, invented data. Source: [mockups.html](design/v2/mockups.html).

| Screen | Dark | Light |
| --- | --- | --- |
| Overview | [overview](design/v2/img/overview.png) | [overview](design/v2/img/overview-light.png) |
| Conversations | [conversations](design/v2/img/conversations.png) | [conversations](design/v2/img/conversations-light.png) |
| Connections | [connections](design/v2/img/connections.png) | [connections](design/v2/img/connections-light.png) |

![Overview](design/v2/img/overview.png)

What the pictures decide:

- The number that matters is set very large and without a box. The call sounds out of the horn and off the page, as on the landing page.
- The worker ring, the "sovereignty" gauge and the latency card leave Overview. One sentence replaces them: "All 13 workers running. 12 messages waiting, usually out in 3 s." The details live in Settings, This server.
- "Need you" shows a cause and a button. If nothing does, the section is one calm sentence.
- The design rule that the call appears in exactly two places (`docs/design/system.md`, section 5) changes to: Overview, Connections, setup, sign-in and empty first-use pages. Never beside a list a person is working in.

## Page map

| New | Holds | Replaces |
| --- | --- | --- |
| Overview | Health, needs, latest | Overview |
| Messages | One log. Filter by channel, direction, state. Detail page per message | Emails, Inbound, SMS messages, Inbound SMS, Push messages, Calls, Inbound calls, Sandbox (as Test) |
| Conversations | Threads by person, SMS and e-mail replies | SMS conversations |
| Broadcasts | E-mail and SMS | Two broadcast pages |
| Automations | Event to message, and inbound rules | Triggers, Routes |
| Templates | All channels | Two template pages |
| Contacts | People, segments, topics, blocked addresses, push devices | Contacts, Segments, Suppressions, Push subscriptions |
| Insights | Delivery, cost, events | Analytics, Costs, Events |
| Connections | Domains, providers, senders of every channel, webhooks, API keys, agents | Domains, Providers, three sender pages, Webhooks, API keys, Connect |
| Settings | Project, people, this server | Settings, Organizations, Projects |

Verifications becomes a tab in Messages. Lookup becomes an action on any phone number. Playground becomes "Try it" in Connections. Data models and public API paths do not change. Old addresses redirect and keep their filters.

Blocked addresses stay a separate list inside Contacts, because they also cover people who are not contacts.

## Work items

### H1 Correct the active menu entry and the trail

- **Evidence.** `web/src/shell/sidebar.tsx` (line 229) uses `NavLink` without `end`, so `/sms/conversations` also marks `/sms`. Push and Voice do the same. Two entries then say `aria-current="page"`. The trail prints raw path parts, including ids (`web/src/shell/app-shell.tsx` (lines 32-50)).
- **Do.** Longest matching path wins. The trail uses page titles and the name of the thing.
- **Accept.** A test walks every route: exactly one entry is active, and no trail contains an id prefix or lower-case path part. This can ship before the new menu.

### H2 Messages that can be found and read

- **Evidence.** Search is sent as an exact number (`internal/api/sms.go`, `internal/store/sms.go` (lines 632-635)), while the sample server matches parts, so tests pass and real use returns nothing. The next-page cursor is ignored, so only 50 messages are reachable. Conversations stop at 100, threads at 100. A viewer's session holds only the old `read` scope, which refuses SMS, push and verification reads (`internal/api/middleware.go` (lines 550-558), `internal/apikey/apikey.go`).
- **Do.** Search by part of a number, name or words. Load more while scrolling, in both directions in a thread. Give the viewer role the read scopes the page promises. Make the sample server follow the same rules as the real one, and test both with one contract suite.
- **Accept.** With 10,000 messages: any message can be reached, "777 000" finds the number, a viewer reads all lists and cannot send.

### H3 Conversations

![Conversations](design/v2/img/conversations.png)

- **Evidence.** Each open reads the project's whole SMS history (`internal/store/sms_conversations.go` (lines 72-121)) and compares with `lower(column)`, which no index covers. The thread keeps a person who is no longer in the filtered list, and changing the sender filter changes the message counts. Bubbles repeat "Outbound", provider and id.
- **Do.** Table `conversations` kept up to date when a message is stored: person, last message, unread, count. Two panes, unread state, day separators, delivery mark under the last bubble, reply with sender, template and time. Name from Contacts. "Stop messages" adds a block after confirmation. New messages arrive through the existing event stream.
- **Accept.** 100,000 messages: list under 50 ms, thread under 50 ms. Back on a phone returns to the same place in the list.

### H4 Menu and shell

- **Do.** Ten entries, no scrolling at 768 px height. The project name and Live or Test state sit at the bottom. Entries can be hidden and pinned. The bottom bar on phones: Overview, Messages, Conversations, Contacts, More.
- **Accept.** Every old address opens the right new page with its filter.

### H5 Overview

- **Evidence.** The ring prints `13/13` at 44 px inside a 124 px ring (`web/src/components/live-ops-pulse.tsx` (lines 63-66)). Version is written "vv1.8.0" on the page and in the sidebar because both add a `v`. Failed counters read one page of 50 and present it as the total. The page fetches 160 full messages every 15 seconds only to work out a delay.
- **Do.** As drawn. One endpoint returns totals per channel, needs with true counts, delay percentiles and latest items.
- **Accept.** Values 0, 7, 1,204, 98,765,432 and "128 of 128" fit at 320, 390, 768, 1024 and 1440 px in both languages. Two requests after sign-in, not about 25.

### H6 Spacing that can be seen

- **Evidence.** The button changes one value used by one rule, table row height (`web/src/styles/herald.css` (line 220)). Cards, lists and 20 page files never react. On phones it is forced back.
- **Do.** Two tested settings, Comfortable and Compact, that change row height, card padding, gaps, list spacing and the menu, from shared tokens. The control moves to Settings, Look, with a live example, and its button leaves the top bar.
- **Accept.** Screenshot tests show a clear change on every page with a list, form or card. Touch targets stay at least 40 px.

### H7 Test mode that means it

- **Evidence.** Only Emails and Sandbox send the mode to the server. Every other page shows live data under a "test" band.
- **Do.** Decide per resource. Where test data exists, filter by it. Where it does not, hide the switch and the band.
- **Accept.** No page shows a live row while the band is visible.

### H8 Connections from one field

![Connections](design/v2/img/connections.png)

| Pasted or pressed | What happens |
| --- | --- |
| A domain | Look up its DNS host. Offer automatic setup through Domain Connect or a Cloudflare token, otherwise the records with copy buttons. Check until ready |
| A provider key | Suggest the provider from the form of the key and always let the person correct it. Send the key only to that provider, after Connect. Fill region and senders from its API |
| An SMTP address | Read host, port, user and encryption, test, save |
| Firebase or Apple key file | Read project, address and key from the file |
| Google or Microsoft | Browser consent. The token exchange for IMAP exists (`internal/imap/oauth.go`), but there is no consent or return page |
| An Android phone | Show a code to scan. The app is signed in and shows its battery |
| A webhook address | Create, send a test event, show the answer |

- One credential for a vendor serves SMS and voice; today Twilio, Telnyx and Plivo are typed twice under different names.
- After connecting, herald offers to send one message to the person's own address.
- **Accept.** A table in `docs/first-send.md` lists fields and presses before and after for every provider. A wrong key says who refused it and what to do.

### H9 Agents sign in through the browser

- **Evidence.** Connect asks the person to create a token, copy a file and edit it. The server has no sign-in for MCP clients.
- **Do.** OAuth 2.1 with PKCE and client registration for `/mcp`, as the MCP specification describes. The consent page shows the project and rights: read (default), send with approval, send. Install buttons for clients that support links, and one address for the rest. Tokens expire and can be revoked. Existing keys keep working.
- **Accept.** Claude Code, Codex, Cursor, OpenCode and VS Code connect with one address and one approval. A security review covers redirects, code reuse and token audience.

### H10 Own controls

- **Evidence.** 37 native selects, 5 date-time fields, 1 date field, 13 checkboxes, 17 number fields, 4 native details, 211 `title` tooltips, 65 forms with the browser's own validation bubbles.
- **Do.** Select with search, date and time with time zone, duration, checkbox, number, tooltip, inline validation. Filters with chips and menus in place of raw query text; the text form stays for those who like it.
- **Accept.** A lint rule keeps native ones out. Czech and English date input both work.

### H11 The landing page's character inside

- **Do.** Bring in: page titles from 30 to 44 px by width, tighter tracking, ink areas in light mode for the one important thing per page, the press movement of buttons, and the short arcs on the main send action. Preload the two main fonts. Do **not** bring in: scroll effects, wire animation or the cost slider; people use the app every day.
- **Accept.** Reduced motion removes all of it. No layout shift from fonts.

### H12 Fewer and lighter requests

- **Evidence.** Eight requests on every page before its own, most repeated each 15 seconds. One request per organisation. `/v1/stats` counts distinct ids over events with no matching index, while rollups exist. Inbound lists carry full headers.
- **Do.** One boot request with true counts. One event stream; polling only when it is down. Statistics from rollups. Lists return list fields. Stop asking for keys after a refusal.
- **Accept.** At most 3 requests per page change. No list above 100 ms on the one-million-message seed already used by `scripts/loadtest`.

### H13 Page-by-page repairs

These were seen while going through every page. Each is fixed on the page that replaces it.

| Page | Seen | Fix |
| --- | --- | --- |
| Analytics | Seven equal cards, last one alone | One chart with a chosen measure, table below |
| Costs | Total row loses its background | One total line, per channel and provider, currency always written |
| Segments | Three stacked buttons in each row | Open the row; other actions in a menu |
| Inbound | Filter counts all 0 above a full list | True counts from the server |
| Providers | "Test" cut off | Test runs by itself; the result is a sentence |
| Routes | Order buttons cut off | Drag, and keyboard Move up and Move down |
| Connect | Steps out of line | Replaced by H9 |
| Verifications | Headings in capitals unlike other tables | One table component |
| SMS on a phone | Filters take three rows, values without names | One filter button; each value has its name |
| Events, Emails | Raw filter text | Filter menu |
| Everywhere | "herald" at the start of a sentence in lower case beside normal text | Keep the name lower case, but do not start sentences with it |

### H14 Czech everywhere

- **Evidence.** `tText` labels are not covered by the test, so "Calls", "Lookup", "Inbound calls" and provider notes stay English. Several dates ignore the chosen time zone.
- **Do.** Cover label sets in the test. One formatter for numbers, money, dates and time zones.
- **Accept.** A run in Czech over every page finds no English sentence.

### H15 Make it yours

- **Do.** Overview sections can be hidden and ordered. Saved filters in Messages, shareable by address. Default channel, sender, time zone and language per person.
- **Accept.** Choices follow the person to another browser.

### H16 First message in five minutes

- **Do.** Empty install to delivered message: connect one thing, send to yourself, see it arrive on Overview. Every empty page has one action that fixes the emptiness.
- **Accept.** Five recorded runs by someone who has not seen herald, all under five minutes, not counting DNS waiting time.

## Order and hand-over

- **First, small and independent:** H1, H2, the ring and version part of H5, H7, H14.
- **Then:** H10 and H12, then H4 with redirects, H5, H3, H13.
- **Then:** H8 and H9 (separate reviews, both handle secrets), H6, H11, H15, H16.

One agent owns `web/src/components/ui` and tokens. One owns `api/openapi.yaml` and generated clients. Compare finished screens with the pictures at the same size and say why where you differ. Run `just check` and `just web-check`.

Not checked: real sending through each provider, voice calls, push on real phones, the live install's performance under load.

Real screenshots and the code sweep behind this plan show a private install, so they are not in the repository. On the owner's computer they are in `.examination/2026-12-27/` of the main checkout, which git ignores.
