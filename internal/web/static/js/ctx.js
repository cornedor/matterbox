// app is what every view shares: the router, the panel, the commands. app.js fills it; a module of its own keeps the
// views from importing each other in circles.
export const app = {};
export default app;

// inSide says that the channel list has the focus, and with it the keys that move and open.
export const inSide = () => document.getElementById('side').contains(document.activeElement);
export const outsideSide = () => !inSide();
