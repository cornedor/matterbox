# matterbox in the browser — `matterbox web`

The same client as a web page: channels, threads, search, tickets, merge requests and
text effects, with the terminal's keys.

```sh
matterbox web            # your account, opens the browser
matterbox web --demo     # a made-up company in memory; no account, nothing is saved
```

It serves the page from your own machine and uses the login, `config.yaml` and message
cache of the terminal UI. Both can run at once, and what you read in one is read in the
other.

The demo has a port of its own, `8486`, so it runs next to your own page.

## Who can reach it

The page acts as you on Mattermost, so it listens on `127.0.0.1:8485` only and asks for
the token in the URL it prints. The browser it opens for you
gets a code that works once instead, because other users of the machine can read a program's
arguments. After that first visit the browser keeps a cookie. The
token is in `web_token` in the config directory (mode `0600`) and stays the same between
runs; delete the file for a new one.

To open it from another machine, a phone for example, it needs TLS:

```sh
matterbox web --addr 0.0.0.0:8485 --remote --cert host.pem --key host.key --host chat.example.com
```

| Flag | Default | |
|---|---|---|
| `--addr` | `127.0.0.1:8485`, demo `127.0.0.1:8486` | address to listen on |
| `--remote` | off | allow an address other machines can reach; needs `--cert` and `--key` |
| `--host` | | extra host name the page is opened under (repeatable) |
| `--no-open` | off | print the URL, don't open the browser |
| `--demo` | off | the made-up company |

## The welcome tour

The first time you open the page a small window shows what is there: the feed, search, the box of
`ctrl+p`, tickets and merge requests, themes and looks, and panels. The examples in it are made up;
the themes and looks in it are the real ones. A feature that comes with an update is announced by a
notice in the corner, which opens the same window on just that feature. "Welcome tour" in the
command palette opens it again. What you have seen is kept in `web_prefs.json` in the config
directory, so it doesn't come back in another browser.

## Looks

`ctrl+,` opens the settings, with an example conversation that follows every change.

A look sets everything about the messages at once: Matterbox (the standard one), Terminal
(dense rows, a colour per person), Messenger (bubbles, your own on the right) or Reader (one
calm column, replies folded). "Look…" in the command palette tries them on the channel you
are in. After that each part can be changed on its own:

| Setting | Choices |
|---|---|
| Message layout | cosy, compact, bubbles |
| Replies in the channel | a quote line, indented, or folded into one row that opens the thread |
| Threads | lines, coloured lines, indent only, or by time |
| Name colours, your messages, pictures, times | how people and their messages stand out |
| Message width, thumbnails, corners, frame | the space around them |

A dot on the picture shows whether the writer is online, away or busy.

There are 28 themes (system, light, dark, Gruvbox, Solarized, Tokyo
Night, Catppuccin, Rosé Pine, Kanagawa, One, Nord, Dracula and more), an accent colour,
density, font size, line height, interface and code fonts, motion, and any CSS variable of
your own as JSON. Code colours and text effects follow the theme. The choices are kept in
`web_prefs.json` in the config directory, so every browser shows the same.

## Panels and layouts

A conversation can have other things beside it: a second conversation, a thread, a ticket, a
merge request, a video or a PDF. Nothing opens there by itself. Ways to do it:

- a right-click and "Open in split", on a channel or person in the sidebar, a message (its
  thread), a ticket or merge request, a file, and a message found by a search;
- the split buttons in a panel's header, which ask what to open;
- dragging a channel or person from the sidebar over a conversation, to the side it should be;
- the pin in the side panel and in the file viewer, for what is open there;
- `ctrl+enter` in the box of `ctrl+p`.

What you open beside a conversation hangs under it: the sidebar shows it on a line below, and
opening the conversation brings it back. With a second *conversation* beside it, it becomes a
layout. Those are at the top of the sidebar, in every team, under the names of what is in them
until you give one a name (double-click). A layout without a name that has one conversation left
hangs under that one again. The `+` there makes a layout of the conversations you pick, and
"Keep as layout…" on a conversation turns what hangs under it into one. Every change can be
undone from its message, or with "Undo layout change" in the palette.

Drag a panel by its header to another side of a panel, to a layout, or to a conversation in the
sidebar. Drag the line between two panels to resize them.

| Key | |
|---|---|
| `alt+\` `alt+-` | split to the right, split below |
| `alt+h` `j` `k` `l` | to the panel on that side; with shift, move the divider |
| `alt+z` | zoom the panel and back, as a double-click on its header |
| `alt+m` | minimise it to the strip at the side |
| `alt+o` | put the two sides under each other, or beside each other |
| `alt+x` | close it |

Only the panel you use marks its messages as read. On a phone the panels are tabs. The layouts
are kept in `layouts.json` in the config directory, so every browser has them.

## Files

A video plays in the message; the button on it opens it large and goes on where it was. There it
has a speed (remembered), picture in picture, and a link to the moment on screen: the message's
own link with `#t=42` behind it, which opens the video there in matterbox and just the message in
other clients. Keys: `space`, `←` `→` 5 seconds, `,` `.` one frame, `c` copies the link, `n` `p`
the next and previous file.

A PDF opens in the browser's own viewer, on a phone in a new tab.

## Link previews

A link in a message has a card, unless it has a ticket or merge request chip already. Per site it
is off, compact or with its image; right-click a card, or see "Link previews" in the settings for
all of them. Out of the box YouTube shows its image and the rest is compact. An image comes from
the site itself, which can then see that you looked; the settings can make it wait for a click.

## Formulas

LaTeX between `$$` and `$$`, or in a ```` ```latex ```` block, is drawn as a formula. A click
copies the LaTeX. A single `$` stays an amount of money.

## Names of groups

A group conversation is named after the others in it, without you. "Your own name for this group…"
in its menu gives it another one that only you see, in the terminal as well; a terminal that is
already open shows it after a restart.

## Keys

The keys are those of the terminal, your `keybindings:` included; `?` lists what works
right now and the bar at the bottom shows the main ones. A browser keeps some
combinations for itself (`ctrl+w`, `ctrl+t`, `ctrl+n`); every action also has a button, a
right-click menu or an entry in the command palette (`f1`).

`ctrl+p` goes to a channel or person. In the same box `>` lists commands, `/` searches
messages, and a question ending in `?` goes to the model when AI search is set up.

## What config.yaml still decides

Combined channels, local teams, Jira, GitLab, GitHub, summaries, AI search, grammar
checking, keybindings, `mark_read_delay` and the other behaviour keys work as described in
[configuration](config.md). Restart `matterbox web` after a change.

## Not in the browser

- The games and the typing animation.
- What only makes sense in a terminal: image protocols, mouse capture, suspending, the
  terminal colour themes under `theme:`.
- The `listen` daemon and its rules run on their own, as before.
