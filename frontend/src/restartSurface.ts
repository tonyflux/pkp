// WebGL can't sample the webview. Rasterize the mounted workspace once, in an
// inert document. Only the moving lens will cover the live UI with this image.
export async function restartSurface(app: HTMLElement, width: number, height: number) {
  const doc = document.implementation.createHTMLDocument();
  const copy = doc.importNode(app, true);
  const elements = app.querySelectorAll("*");
  const copies = copy.querySelectorAll("*");
  const scopes = new Set<string>();
  const images = new Map<string, string>();
  for (let i = 0; i < elements.length; i++) {
    const el = elements[i], clone = copies[i];
    for (const name of el.getAttributeNames()) if (name.startsWith("data-v-")) scopes.add(name);
    // A serialized scrollport starts at zero. Offset its contents, not the clip.
    if (el.scrollLeft || el.scrollTop) {
      const offset = `${-el.scrollLeft}px ${-el.scrollTop}px`;
      for (let child = clone.firstElementChild; child; child = child.nextElementSibling) {
        (child as HTMLElement).style.setProperty("translate", offset);
      }
    }
    if (el instanceof HTMLImageElement && clone instanceof HTMLImageElement) {
      // Never refetch an avatar or embed a remote URL in the texture.
      clone.removeAttribute("srcset");
      const url = el.currentSrc;
      if (!images.has(url)) images.set(url, embeddedImage(el));
      const src = images.get(url);
      if (src) clone.src = src;
      else {
        clone.removeAttribute("src");
        clone.style.visibility = "hidden";
      }
    }
  }

  // Preserve container queries, pseudo-elements and the actual theme. Skip
  // scoped rules for unmounted views instead of serializing the entire app CSS.
  const css = doc.createElement("style");
  const rules: string[] = [];
  for (let i = 0; i < document.styleSheets.length; i++) {
    const sheet = document.styleSheets[i];
    if (sheet.disabled) continue;
    const list = sheet.cssRules;
    for (let j = 0; j < list.length; j++) {
      const rule = list[j];
      const scope = rule instanceof CSSStyleRule && /\[(data-v-\w+)\]/.exec(rule.selectorText);
      if (!scope || scopes.has(scope[1])) rules.push(rule.cssText);
    }
  }
  css.textContent = rules.join("\n") + "\n* { animation: none !important; transition: none !important }";
  const svg = doc.createElementNS("http://www.w3.org/2000/svg", "svg");
  for (const name of ["lang", "data-theme", "data-skin", "data-transparency", "style"]) {
    const value = document.documentElement.getAttribute(name);
    if (value !== null) svg.setAttribute(name, value);
  }
  const host = doc.createElementNS(svg.namespaceURI, "foreignObject");
  // Keep the SVG viewport in CSS pixels. Scaling it instead of the destination
  // canvas breaks fixed descendants and media queries on Retina WebKit.
  for (const node of [svg, host]) {
    node.setAttribute("width", String(width));
    node.setAttribute("height", String(height));
  }
  const body = doc.createElement("body");
  body.append(css, copy);
  host.append(body);
  svg.append(host);
  // Vue's development comments can contain '--', which is invalid XML.
  const xml = new XMLSerializer().serializeToString(svg).replace(/<!--[\s\S]*?-->/g, "");
  const image = new Image();
  image.src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(xml);
  await image.decode();
  return image;
}

function embeddedImage(image: HTMLImageElement) {
  if (!image.complete || !image.naturalWidth || !image.currentSrc) return "";
  const url = new URL(image.currentSrc);
  if (url.protocol === "data:") return image.currentSrc;
  if (url.origin !== location.origin) return "";
  const canvas = document.createElement("canvas");
  const scale = Math.min(1, 1024 / Math.max(image.naturalWidth, image.naturalHeight));
  canvas.width = Math.max(1, Math.round(image.naturalWidth * scale));
  canvas.height = Math.max(1, Math.round(image.naturalHeight * scale));
  const ctx = canvas.getContext("2d");
  if (!ctx) return "";
  ctx.drawImage(image, 0, 0, canvas.width, canvas.height);
  return canvas.toDataURL();
}
