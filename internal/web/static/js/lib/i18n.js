// The interface is English only. T fills %s and %d in a text shared with Laneway's libraries.
export const T = (msg, ...args) => { let i = 0; return msg.replace(/%[sd]/g, m => (i < args.length ? String(args[i++]) : m)); };
