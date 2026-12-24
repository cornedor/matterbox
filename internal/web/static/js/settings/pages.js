// The pages of the settings, in the order of the menu. `live` has the example conversation on top; `isConfig` needs config.yaml.
export const PAGES = [
  { id: 'look', name: 'Messages', icon: 'message-circle', group: 'How it looks', live: true, note: 'For every browser you open matterbox in.', words: 'look layout replies threads' },
  { id: 'theme', name: 'Theme and room', icon: 'sparkles', group: 'How it looks', live: true, words: 'colours dark light accent density motion' },
  { id: 'fonts', name: 'Fonts', icon: 'type', group: 'How it looks', live: true },
  { id: 'links', name: 'Link previews', icon: 'link', group: 'How it looks' },
  { id: 'window', name: 'Window and notifications', icon: 'bell', group: 'How it looks' },
  { id: 'reading', name: 'Reading and writing', icon: 'pencil', group: 'How it works', isConfig: true, words: 'mark read reactions emoji' },
  { id: 'sidebar', name: 'Sidebar', icon: 'layers', group: 'How it works', isConfig: true, note: 'Mattermost knows nothing of these: they are yours, here and in the terminal.', words: 'combined channels local teams' },
  { id: 'keys', name: 'Keys', icon: 'keyboard', group: 'How it works', isConfig: true, note: 'Press the plus to add a key to an action. They are the same in the terminal.', words: 'shortcuts keybindings' },
  { id: 'connections', name: 'Connections', icon: 'zap', group: 'Extras', isConfig: true, words: 'jira gitlab github telegram token' },
  { id: 'ai', name: 'AI', icon: 'wand-sparkles', group: 'Extras', isConfig: true, note: 'Runs on a model you choose, on your own machine if you want.', words: 'summary model search' },
  { id: 'phone', name: 'Your phone', icon: 'monitor-smartphone', group: 'Extras', isConfig: true, note: 'What matterbox sends you when you are not at your computer.', words: 'telegram quiet hours daemon' },
  { id: 'rules', name: 'Rules', icon: 'list-filter', group: 'Extras', isConfig: true, words: 'automation notify listen' },
  { id: 'terminal', name: 'Terminal', icon: 'code', group: 'More', isConfig: true, note: 'Only for matterbox in a terminal. Restart it after a change.' },
  { id: 'about', name: 'About', icon: 'info', group: 'More', isConfig: true, words: 'version telemetry update' },
];
