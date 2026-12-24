# Bundled fonts

Latin subsets (Basic Latin, Latin-1, common punctuation and arrows) as woff2, all SIL Open Font License 1.1 (texts in `LICENSES/`). Made with fontTools: `varLib.instancer` (weight 400-700; `opsz` and `wdth` pinned) then `pyftsubset --layout-features='*'` (ligatures kept, hinting dropped). Sources: `google/fonts` on GitHub, `ofl/<family>/`.

UI: Inter, IBM Plex Sans, Atkinson Hyperlegible Next, Source Sans 3, Lexend. Mono: JetBrains Mono, Fira Code, Cascadia Code (all three with ligatures), IBM Plex Mono, Source Code Pro.

`css/fonts.css` declares the faces; a browser fetches a file only when the chosen font uses it.
