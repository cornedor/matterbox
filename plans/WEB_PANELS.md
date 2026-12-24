# Web: panels, layouts, viewer, link previews

Status: built on the branch `web-panels`, not merged. `docs/web.md` tells what it does for the
user; this is what was decided and why.

## Panels and layouts

- **The rule.** A thing opened beside a conversation hangs under it. A second conversation beside it
  makes it a layout. So the sidebar needs no second kind of row for "my chat with a video".
- **Nothing opens in a split by itself.** A normal click does what it always did; a thread, ticket or
  merge request still opens in the temporary side panel, where a pin turns it into a panel.
- **Clicking a conversation** opens it with what hangs under it and leaves the layouts alone.
  Following a link to a conversation that is in the layout on screen gives it the focus there.
- **Things under a conversation** take one line in the sidebar, never more: two, then `+N`.
- **Kept until closed.** An unnamed layout with one conversation left folds back under it; what hung
  there already joins minimised. A named layout stays a layout.
- **Unread.** Counts are on the conversations only; a layout has a bold name and a dot. Only the
  focused panel marks as read, and the focus does not follow the mouse.
- **The sidebar holds still** while the pointer is over it, and scrolls along when a layout is added
  above what is on screen. With a layout open, a tab only changes the list, to drag from.
- **Nothing is mounted again** when panels move: the elements stay where they are in the page and only
  get another place on screen, so a video plays on and a half-typed message stays.

Where it is: `internal/layouts` keeps the arrangements (`layouts.json`, one entry per stage, merged per
entry so two browsers don't overwrite each other). `js/layouts.js` has every change as a function on
that data, `js/stage.js` draws it, `js/drag.js` does the dragging, `js/nav.js` the sidebar. The focus
is kept per browser.

## Viewer

- A link to a moment is the permalink with `#t=`: other clients ignore it and show the message.
- Files over 64 MB are passed on with their range instead of kept in memory, so seeking works.

## Link previews

- Order: a link with a chip has no card; then the rule of the site or the domain above it; then the
  default. `js/links.js`.
- The image is loaded from the site by the browser, at once or after a click.

## Formulas

- `treeblood` turns LaTeX into MathML in Go. Its output holds text and class names of the message as
  they are, so `internal/web/formula.go` writes it again from a list of elements and attributes.
- Macros (`\def`, `\newcommand`) are refused: one can double itself until memory runs out.

## Later

- The layouts in the terminal; `layouts.json` is made for both.
- An editor for screenshots (arrows, blur). Parked.
- Perhaps: details of a ticket on hover, Mermaid, CSV as a table or chart, reminders, screen
  recording, a linked message as a quote.
- Not: voice messages, before/after slider, a gallery of a channel.
