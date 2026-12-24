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

Live messages come over a WebSocket. When a proxy in front of the page doesn't pass those on, the page
uses an ordinary stream instead; a browser then has room for about five open tabs.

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

## The feed

Everything unread on one page, a card per conversation: what is for you first, then the channels.

- A click anywhere on a message opens it in its conversation; `enter` does so for the one under the
  cursor. Going back brings you to the same place in the feed.
- `R` answers a message in its thread and `i` writes in the conversation, both without leaving the
  feed. A conversation you wrote in is read; its card stays until you press "Done".
- `m` marks a conversation as read and `A` marks all of them. "Undo" or `ctrl+z` takes that back for
  ten seconds.
- `pgdown` and `pgup` go to the next and previous conversation, `j` and `k` to the next and previous
  message. `M` shows muted channels too.

A long card starts with its last messages and those that mention you. New messages never move what
you are reading: a button at the top says so when something came in above it.

## The welcome tour

The first time you open the page a small window shows what is there: the feed, search, the box of
`ctrl+p`, tickets and merge requests, themes and looks, and panels. The examples in it are made up;
the themes and looks in it are the real ones. A feature that comes with an update is announced by a
notice in the corner, which opens the same window on just that feature. "Welcome tour" in the
command palette opens it again. What you have seen is kept in `web_prefs.json` in the config
directory, so it doesn't come back in another browser.

## Looks

"Messages" in the [settings](#settings) (`ctrl+,`) has an example conversation that follows every
change.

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

An SVG and a JPEG XL are pictures. A browser that can't show JPEG XL gets a file to download. The
`<>` button in the viewer shows an SVG's source. Nothing in an SVG runs or is fetched, and one
that is too heavy to draw (over 4 MB, tens of thousands of shapes, far fewer when it moves, many filters)
stays a file: its source and the download still work.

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

## Search

Search looks through the messages in the cache. A word matches the start of a word, and all of them
have to be in the message. These narrow it down:

| | |
|---|---|
| `"exact words"` | these words next to each other |
| `-word`, `-"exact words"` | not with this in it |
| `from:robin`, `from:me` | written by one person; repeat it for more |
| `in:builds`, `team:harbor` | in a channel, in a team |
| `after:2026-01-31`, `before:…`, `on:…` | later than, earlier than or on a day; `today` and `yesterday` work too |

With only a person or a day you get their latest messages. A `~` in front searches by meaning, when
that is set up.

## Settings

`ctrl+,` opens them. There is a page per subject, `[` and `]` turn the pages, and the field at the
top finds a setting on any of them. `j` and `k` move, `h` and `l` change, `Delete` puts the default
back.

How it looks is kept in `web_prefs.json`, for every browser. The rest is [`config.yaml`](config.md),
which the terminal and the daemon read too: a change is written there, with your comments left
alone, and works at once in the browser. What can only be written by hand is `server_url` and the
terminal colours under `theme:`.

### Keys

Press the plus next to an action and then the key you want. A key that something else has already
is refused, and says what has it.

### Connections

Jira, GitLab, GitHub, Telegram, a chat model, search by meaning, LanguageTool and Giphy each have a
guide: where to find what it needs, a try before anything is saved, and what to pick from after
that, like the projects of your Jira or the chat of your Telegram bot. The addresses of Jira and
GitLab are found in the messages you have.

A saved token is never shown again. It belongs to the address it was saved with: with another
address the page asks for the token of that one. A token from a variable or from `glab` or `gh` is
used and named, not copied. So with `glab auth login` done for your GitLab, the address is all you
fill in; choose Token when `glab` asks how, a sign-in through its browser page doesn't work here.

### Your phone

What [`matterbox listen`](config.md#the-listen-daemon) sends to Telegram and when: mentions, direct
messages, quiet hours. The page tells whether the daemon runs and has the command to start it; it
doesn't start it for you.

### Rules

The [rules](rules.md) of the daemon, in the order they are tried. Turn one off, drag it to another
place, or start from an example. The editor tells in words what a rule does, whether it can run,
and which of your last messages it would have fired on; "Try a message" under the list shows what
every rule does with a message you make up. Trying never runs an action. "Make a rule for messages
like this" in the menu of a message starts one from it.

A rule that runs a program or calls a webhook asks for a yes when you save it. With `--remote` the
page can't write such a rule at all: put it in `config.yaml`.

## Not in the browser

- The games and the typing animation.
- What only makes sense in a terminal: image protocols, mouse capture, suspending, the
  terminal colour themes under `theme:`.
- The `listen` daemon runs on its own; the browser only tells it to read the rules again.
