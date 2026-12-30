/// <reference types="vite/client" />

// Vite builds project each entry to one Text; Vue-only dev servers return the original Entry.
type LocaleCatalog = Record<string, import("./locales/types").Text | import("./locales/types").Entry>;
declare module "*?lang=tw" { const catalog: LocaleCatalog; export default catalog; }
declare module "*?lang=en" { const catalog: LocaleCatalog; export default catalog; }
declare module "*?lang=ja" { const catalog: LocaleCatalog; export default catalog; }
declare module "*?lang=ko" { const catalog: LocaleCatalog; export default catalog; }
