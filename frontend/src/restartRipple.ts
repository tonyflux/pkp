import { restartSurface } from "./restartSurface";
import fragment from "./restartWave.frag?raw";

const duration = 1480;
const vertex = `#version 300 es
out vec2 uv;
void main() {
  vec2 p = vec2(gl_VertexID == 1 ? 2. : 0., gl_VertexID == 2 ? 2. : 0.);
  uv = vec2(p.x, 1. - p.y);
  gl_Position = vec4(p * 2. - 1., 0., 1.);
}`;

// Only the wave samples the texture. Its transparent centre immediately gives
// the page back to the live DOM, without swapping pages or animating layout.
function prepareWave(gl: WebGL2RenderingContext, image: HTMLImageElement, rect: DOMRect, x: number, y: number, reach: number) {
  const program = gl.createProgram();
  if (!program) return;
  for (const [type, source] of [[gl.VERTEX_SHADER, vertex], [gl.FRAGMENT_SHADER, fragment]] as const) {
    const shader = gl.createShader(type);
    if (!shader) return;
    gl.shaderSource(shader, source);
    gl.compileShader(shader);
    gl.attachShader(program, shader);
    gl.deleteShader(shader);
  }
  gl.linkProgram(program);
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) return;
  gl.useProgram(program);

  const surface = document.createElement("canvas");
  surface.width = gl.drawingBufferWidth;
  surface.height = gl.drawingBufferHeight;
  const ctx = surface.getContext("2d");
  const texture = gl.createTexture();
  if (!ctx || !texture) return;
  ctx.drawImage(image, 0, 0, surface.width, surface.height);
  gl.bindTexture(gl.TEXTURE_2D, texture);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR);
  gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, surface);
  gl.generateMipmap(gl.TEXTURE_2D);
  if (gl.getError() !== gl.NO_ERROR) return;

  gl.uniform2f(gl.getUniformLocation(program, "viewport"), innerWidth, innerHeight);
  gl.uniform4f(gl.getUniformLocation(program, "button"), x, y, rect.width / 2, rect.height / 2);
  gl.uniform1f(gl.getUniformLocation(program, "dark"), document.documentElement.dataset.theme === "dark" ? 1 : 0);
  const progress = gl.getUniformLocation(program, "progress");
  const radius = gl.getUniformLocation(program, "radius");
  // Take the trailing edge of the lens beyond even the farthest corner.
  const end = reach + Math.min(300, Math.max(170, Math.min(innerWidth, innerHeight) * .32));
  return (phase: number) => {
    const travel = Math.max(0, (phase - .12) / .88);
    gl.uniform1f(progress, phase);
    gl.uniform1f(radius, rect.height / 2 + end * (1 - (1 - travel) ** 2.25));
    gl.drawArrays(gl.TRIANGLES, 0, 3);
  };
}

// On webviews without GPU textures, move the individual controls as the
// ring reaches them. This path needs neither a page capture nor SVG filters.
function simpleWave(layer: HTMLElement, app: HTMLElement | null, x: number, y: number, reach: number, animations: Animation[]) {
  const controls = app?.querySelectorAll<HTMLElement>(".nav button, .rail button, .toolbar, .update-settings > *, .signedout-settings-head, .update-dialog .sheet > *");
  controls?.forEach((control) => {
    const rect = control.getBoundingClientRect();
    const dx = rect.left + rect.width / 2 - x, dy = rect.top + rect.height / 2 - y;
    const distance = Math.hypot(dx, dy);
    if (!rect.width || !distance) return;
    const displacement = 12 / distance;
    animations.push(control.animate([
      { transform: "none" },
      { transform: `translate(${dx * displacement}px, ${dy * displacement}px) scale(1.025)`, offset: .32 },
      { transform: `translate(${-dx * displacement * .3}px, ${-dy * displacement * .3}px)`, offset: .7 },
      { transform: "none" },
    ], { delay: 620 * distance / reach, duration: 400, easing: "ease-in-out" }));
  });
  layer.style.cssText += `left:${x - reach}px;top:${y - reach}px;width:${2 * reach}px;height:${2 * reach}px;background:radial-gradient(closest-side,transparent 45%,rgba(127,84,255,.16) 65%,rgba(43,134,255,.4) 76%,rgba(103,232,248,.38) 80%,transparent 94%);`;
  const ring = layer.animate([
    { transform: "scale(.02)", opacity: 0 },
    { transform: "scale(.18)", opacity: 1, offset: .12 },
    { transform: "scale(1.11)", opacity: .9, offset: .78 },
    { transform: "scale(1.5)", opacity: 0 },
  ], { duration: 1020, easing: "ease-out" });
  animations.push(ring);
  return ring;
}

// Only cancellation invalidates the install. Missing or degraded graphics do not.
export function restartRipple(origin: HTMLElement, signal: AbortSignal): Promise<boolean> {
  const root = document.documentElement;
  if (signal.aborted || root.hasAttribute("data-locked")) return Promise.resolve(false);
  const motion = window.matchMedia?.("(prefers-reduced-motion: reduce)");
  if (document.hidden || motion?.matches || typeof origin.animate !== "function") return Promise.resolve(true);

  const app = document.getElementById("app");
  const rect = origin.getBoundingClientRect();
  const x = rect.left + rect.width / 2, y = rect.top + rect.height / 2;
  const reach = Math.hypot(Math.max(x, innerWidth - x), Math.max(y, innerHeight - y));
  return new Promise((resolve) => {
    const layer = document.createElement("div");
    layer.setAttribute("aria-hidden", "true");
    layer.style.cssText = "position:fixed;inset:0;z-index:2147483646;pointer-events:none;overflow:hidden;";
    document.body.appendChild(layer);
    const animations: Animation[] = [];
    const lock = new MutationObserver(cancel);
    let gl: WebGL2RenderingContext | null = null;
    let frame = 0;
    let done = false;
    // A paused webview, failed image decode or lost GPU must never strand Install.
    const timer = window.setTimeout(finish, duration + 800);
    function finish() { settle(true); }
    function cancel() { settle(false); }
    function settle(completed: boolean) {
      if (done) return;
      done = true;
      window.clearTimeout(timer);
      if (frame) cancelAnimationFrame(frame);
      lock.disconnect();
      signal.removeEventListener("abort", cancel);
      document.removeEventListener("visibilitychange", finish);
      window.removeEventListener("resize", finish);
      window.removeEventListener("scroll", finish, true);
      motion?.removeEventListener?.("change", finish);
      for (const animation of animations) {
        animation.onfinish = animation.oncancel = null;
        animation.cancel();
      }
      layer.remove();
      gl?.getExtension("WEBGL_lose_context")?.loseContext();
      resolve(completed && !root.hasAttribute("data-locked"));
    }
    signal.addEventListener("abort", cancel, { once: true });
    document.addEventListener("visibilitychange", finish);
    window.addEventListener("resize", finish);
    window.addEventListener("scroll", finish, true);
    motion?.addEventListener?.("change", finish);
    lock.observe(root, { attributes: true, attributeFilter: ["data-locked"] });

    function fallback() {
      if (done) return;
      try {
        const ring = simpleWave(layer, app, x, y, reach, animations);
        ring.onfinish = finish;
        ring.oncancel = cancel;
      } catch {
        // Some embedded renderers expose animate() but reject the keyframes.
        finish();
      }
    }
    if (!app || !window.WebGL2RenderingContext) return fallback();

    async function play(workspace: HTMLElement) {
      const canvas = document.createElement("canvas");
      const scale = Math.min(devicePixelRatio, 2, Math.sqrt(3_400_000 / (innerWidth * innerHeight)));
      canvas.width = Math.round(innerWidth * scale);
      canvas.height = Math.round(innerHeight * scale);
      canvas.style.cssText = "display:block;width:100%;height:100%";
      gl = canvas.getContext("webgl2", { antialias: false, depth: false });
      if (!gl) return fallback();
      canvas.addEventListener("webglcontextlost", finish, { once: true });
      // Let Vue paint the pressed/disabled state into the texture too.
      await Promise.resolve();
      if (done) return;
      const image = await restartSurface(workspace, innerWidth, innerHeight);
      if (done) return;
      const draw = prepareWave(gl, image, rect, x, y, reach);
      if (!draw) return fallback();
      layer.append(canvas);
      let start: number | undefined;
      const tick = (now: number) => {
        start ??= now;
        if (now - start >= duration) return finish();
        draw((now - start) / duration);
        frame = requestAnimationFrame(tick);
      };
      frame = requestAnimationFrame(tick);
    }
    // A restricted renderer can reject reading CSS or uploading SVG pixels.
    void play(app).catch(fallback);
  });
}
