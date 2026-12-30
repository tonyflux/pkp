// Resolve the window without importing the workspace, its reactive data or
// its event subscriptions into the menu and desktop dock.
const name = new URLSearchParams(location.search).get("window");
export const windowRole = name === "viewer" || name === "player" || name === "menubar" || name === "edgedock" ? name : "main";
// Only a native main document participates in placement and menu delivery.
export const mainPage = windowRole === "main" ? Number(document.documentElement.dataset.pkpPage || 0) : 0;
