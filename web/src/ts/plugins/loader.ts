import { route, routePrefix } from "../core/route.ts";
import { showDelayedLoading } from "../core/loading.ts";
// Only core code runs in Kumbuka's document. Browser modules receive their own
// marked block's text inside a sandboxed frame and cannot return host HTML.
type Root = Document | HTMLElement;
type CommandTarget = {
  module_id: string;
  surface: string;
};
type Module = {
  plugin_id: string;
  module_id: string;
  digest: string;
  name: string;
  frame_url: string;
  commands?: CommandTarget[];
};
type Active = {
  frame: HTMLIFrameElement;
  source: HTMLElement;
  version: string;
  finish: () => void;
  ready: Promise<void>;
  cleanup: () => void;
  restoreSource: () => void;
  stopLoading: () => void;
};
const active = new Map<HTMLElement, Active>();
const downloadButtons = new WeakSet<HTMLButtonElement>();
const deferred = new Map<HTMLElement, Module>();
let visibilityObserver: IntersectionObserver | undefined;
let catalog: Module[] | undefined;
let watching = false;
const identifier = /^[a-z0-9][a-z0-9._-]{0,127}$/;
function validCommandTarget(value: unknown): value is CommandTarget {
  if (typeof value !== "object" || value === null) return false;
  const target = value as Record<string, unknown>;
  return (
    typeof target.module_id === "string" &&
    identifier.test(target.module_id) &&
    typeof target.surface === "string" &&
    target.surface.length > 0 &&
    target.surface.length <= 64
  );
}

function validModule(value: unknown): value is Module {
  if (typeof value !== "object" || value === null) return false;
  const m = value as Record<string, unknown>;
  return (
    typeof m.plugin_id === "string" &&
    identifier.test(m.plugin_id) &&
    typeof m.module_id === "string" &&
    identifier.test(m.module_id) &&
    typeof m.digest === "string" &&
    /^[a-f0-9]{64}$/.test(m.digest) &&
    typeof m.name === "string" &&
    typeof m.frame_url === "string" &&
    (m.commands === undefined ||
      (Array.isArray(m.commands) && m.commands.every(validCommandTarget)))
  );
}
function modules(): Module[] {
  if (catalog) return catalog;

  const source = document.getElementById("kumbuka-plugin-modules");
  if (!(source instanceof HTMLScriptElement)) return (catalog = []);

  let data: unknown;
  try {
    data = JSON.parse(source.textContent || "[]");
  } catch {
    return (catalog = []);
  }
  if (!Array.isArray(data) || !data.every(validModule)) return (catalog = []);

  const basePath = document.body.dataset.staticBasePath || route("/");
  const pluginBase = new URL(
    basePath.replace(/\/?$/, "/") + "plugins/",
    location.origin,
  );
  catalog = data.filter((module) => {
    const frame = new URL(module.frame_url, location.href);
    return (
      frame.origin === location.origin &&
      frame.pathname.startsWith(pluginBase.pathname) &&
      !frame.search &&
      !frame.hash
    );
  });
  return catalog;
}

const pageSurfaces = new Set([
  "page.details",
  "page.after-content",
  "page.aside",
]);

type CommandResponse = {
  redirect?: string;
};

function isCommandResponse(value: unknown): value is CommandResponse {
  if (typeof value !== "object" || value === null) return false;
  const response = value as Record<string, unknown>;
  return (
    response.redirect === undefined || typeof response.redirect === "string"
  );
}

async function submitPluginCommand(
  pluginID: string,
  target: CommandTarget,
  action: string,
): Promise<boolean> {
  const page = document.body.dataset.currentPage?.trim() || "";
  if (pageSurfaces.has(target.surface) && !page) return true;

  const fields = new URLSearchParams({
    surface: target.surface,
    next: `${location.pathname.slice(routePrefix().length)}${location.search}`,
    response: "json",
  });
  if (pageSurfaces.has(target.surface)) fields.set("page", page);

  let response: Response;
  try {
    response = await fetch(
      route(
        `/plugins/actions/${encodeURIComponent(pluginID)}/${encodeURIComponent(target.module_id)}/${encodeURIComponent(action)}`,
      ),
      {
        method: "POST",
        headers: {
          Accept: "application/json",
          "Content-Type": "application/x-www-form-urlencoded;charset=UTF-8",
        },
        body: fields,
        credentials: "same-origin",
      },
    );
  } catch {
    location.reload();
    return false;
  }

  if (!response.ok) {
    location.reload();
    return false;
  }

  let result: unknown;
  try {
    result = await response.json();
  } catch {
    location.reload();
    return false;
  }
  if (!isCommandResponse(result)) {
    location.reload();
    return false;
  }

  const redirect = result.redirect?.trim() || "";
  if (redirect === "") return true;
  if (!redirect.startsWith("/") || redirect.startsWith("//")) {
    location.reload();
    return false;
  }

  location.assign(redirect);
  return false;
}

function remove(block: HTMLElement): void {
  const state = active.get(block);
  if (!state) return;
  state.cleanup();
  state.stopLoading();
  state.frame.remove();
  state.restoreSource();
  block.classList.remove("kumbuka-plugin-loading");
  block.removeAttribute("aria-busy");
  state.finish();
  active.delete(block);
}

function isPluginFrameMessage(
  event: MessageEvent<unknown>,
  frame: HTMLIFrameElement,
): boolean {
  return (
    event.source === frame.contentWindow &&
    typeof event.data === "object" &&
    event.data !== null
  );
}

function isPluginLinkMessage(
  data: Record<string, unknown>,
): data is Record<string, unknown> & { href: string } {
  return (
    data.type === "kumbuka-plugin-link" &&
    typeof data.href === "string" &&
    navigator.userActivation.isActive
  );
}

function isPluginCommandMessage(
  data: Record<string, unknown>,
): data is Record<string, unknown> & { module: string; action: string } {
  return (
    data.type === "kumbuka-plugin-command" &&
    typeof data.module === "string" &&
    identifier.test(data.module) &&
    typeof data.action === "string" &&
    identifier.test(data.action)
  );
}

function isPluginReadyMessage(
  data: Record<string, unknown>,
): data is Record<string, unknown> & { height: number; width?: number } {
  return (
    data.type === "kumbuka-plugin-ready" &&
    typeof data.height === "number" &&
    Number.isFinite(data.height)
  );
}

function mount(block: HTMLElement, module: Module): Promise<void> {
  const htmlInput = block.dataset.kumbukaInput === "html";
  const source = block.querySelector<HTMLElement>(
    htmlInput ? ":scope > [data-kumbuka-fallback]" : ":scope > pre",
  );
  if (
    !source ||
    (htmlInput ? source.innerHTML.length : source.textContent?.length || 0) >
      1_000_000
  )
    return Promise.resolve();
  const transfer = new AbortController();
  const html = htmlInput
    ? prepareHTML(source, transfer.signal).catch(() => null)
    : Promise.resolve("");
  const sourceDisplay = source.style.getPropertyValue("display");
  const sourceDisplayPriority = source.style.getPropertyPriority("display");
  const restoreSource = () => {
    source.hidden = false;
    if (sourceDisplay)
      source.style.setProperty("display", sourceDisplay, sourceDisplayPriority);
    else source.style.removeProperty("display");
  };
  const frame = document.createElement("iframe");
  // Render according to the plugin block's declared presentation. Some block
  // plugins use a span as their sanitizer-safe host but style it as a block.
  const inline = getComputedStyle(block).display.startsWith("inline");
  frame.className = inline
    ? "kumbuka-plugin-frame kumbuka-plugin-frame-inline"
    : "kumbuka-plugin-frame";
  frame.title = module.name;
  frame.setAttribute("sandbox", "allow-scripts");
  frame.setAttribute("referrerpolicy", "no-referrer");
  frame.setAttribute(
    "allow",
    "camera 'none'; microphone 'none'; geolocation 'none'",
  );
  frame.src = module.frame_url;
  frame.style.visibility = "hidden";
  const token = Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
  let finish!: () => void;
  const ready = new Promise<void>((resolve) => {
    finish = resolve;
  });
  const timeout = window.setTimeout(() => remove(block), 15000);
  let commandQueue = Promise.resolve(true);
  const message = async (event: MessageEvent<unknown>) => {
    if (!isPluginFrameMessage(event, frame)) return;
    const data = event.data as Record<string, unknown>;
    if (data.type === "kumbuka-plugin-listening") {
      const content = await html;
      if (active.get(block)?.frame !== frame) return;
      if (content === null) {
        remove(block);
        return;
      }
      frame.contentWindow?.postMessage(
        {
          type: "kumbuka-plugin-render",
          token,
          source: source.textContent || "",
          html: content,
          locale: document.documentElement.lang || "en",
          colors: themeColors(),
          theme: document.documentElement.style.colorScheme,
        },
        "*",
      );
      return;
    }
    if (data.token !== token) return;
    if (isPluginLinkMessage(data)) {
      const links = [...source.querySelectorAll<HTMLAnchorElement>("a[href]")];
      const link = links.find((link) => link.href === data.href);
      if (link && /^https?:$/.test(new URL(link.href).protocol)) {
        if (link.target === "_blank")
          window.open(link.href, "_blank", "noopener,noreferrer");
        else location.assign(link.href);
      }
      return;
    }
    if (isPluginCommandMessage(data)) {
      const target = module.commands?.find(
        (candidate) => candidate.module_id === data.module,
      );
      if (target && !block.closest("[data-editor-preview]")) {
        commandQueue = commandQueue.then((continueCommands) =>
          continueCommands
            ? submitPluginCommand(module.plugin_id, target, data.action)
            : false,
        );
      }
      return;
    }
    if (isPluginReadyMessage(data)) {
      frame.style.height = `${Math.min(10000, Math.max(24, data.height))}px`;
      if (
        inline &&
        typeof data.width === "number" &&
        Number.isFinite(data.width)
      )
        frame.style.width = `${Math.min(480, Math.max(72, data.width))}px`;
      source.hidden = true;
      source.style.setProperty("display", "none", "important");
      active.get(block)?.stopLoading();
      block.classList.remove("kumbuka-plugin-loading");
      block.removeAttribute("aria-busy");
      frame.style.visibility = "visible";
      frame.dataset.pluginReady = "true";
      clearTimeout(timeout);
      finish();
    } else if (data.type === "kumbuka-plugin-error") {
      remove(block);
    }
  };
  // Code-rendering plugins have no useful static fallback while the sandbox loads.
  // HTML plugins keep their authored fallback visible until the frame is ready.
  const needsPlaceholder = !htmlInput && !inline;
  const stopLoading = needsPlaceholder
    ? showDelayedLoading(block, `Loading ${module.name || "plugin"}…`)
    : () => {};
  window.addEventListener("message", message);
  active.set(block, {
    frame,
    source,
    ready,
    finish,
    version: module.digest,
    cleanup: () => {
      transfer.abort();
      clearTimeout(timeout);
      window.removeEventListener("message", message);
    },
    restoreSource,
    stopLoading,
  });
  if (needsPlaceholder) {
    block.classList.add("kumbuka-plugin-loading");
    block.setAttribute("aria-busy", "true");
  }
  block.append(frame);
  return ready;
}
// Large Mermaid bundles are parsed separately in each sandbox. Keep distant
// browser modules out of the critical path until they approach the viewport.
function cancelDeferred(block: HTMLElement): void {
  deferred.delete(block);
  visibilityObserver?.unobserve(block);
}

function mountWhenNear(block: HTMLElement, module: Module): Promise<void> {
  // Preview staging is intentionally offscreen and must finish rendering before
  // it is swapped into view. Other browsers without IntersectionObserver render
  // eagerly as before.
  if (
    block.closest("[data-editor-preview]") ||
    typeof IntersectionObserver === "undefined"
  )
    return mount(block, module);
  if (!visibilityObserver) {
    visibilityObserver = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (!entry.isIntersecting) continue;
          const block = entry.target as HTMLElement;
          const module = deferred.get(block);
          cancelDeferred(block);
          if (module && block.isConnected && !active.has(block))
            void mount(block, module);
        }
      },
      { rootMargin: "600px 0px" },
    );
  }
  deferred.set(block, module);
  visibilityObserver.observe(block);
  return Promise.resolve();
}

// Wire inert, bounded text downloads in the parent document, never inside a sandbox.
function setupPluginDownloads(root: Root): void {
  for (const button of root.querySelectorAll<HTMLButtonElement>(
    "[data-kumbuka-plugin][data-kumbuka-module] > button[data-kumbuka-download][data-kumbuka-payload]",
  )) {
    if (downloadButtons.has(button)) continue;
    const filename = button.dataset.kumbukaDownload || "";
    const payload = button.dataset.kumbukaPayload || "";
    if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,119}\.(yaml|yml|json|txt)$/.test(filename) || !payload || payload.length > 349528) continue;
    let bytes: Uint8Array<ArrayBuffer>;
    try {
      bytes = Uint8Array.from(atob(payload), (character) => character.charCodeAt(0));
      if (bytes.length > 262144) continue;
      new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    } catch { continue; }
    downloadButtons.add(button);
    button.addEventListener("click", (event) => {
      if (!event.isTrusted || !navigator.userActivation.isActive) return;
      const url = URL.createObjectURL(new Blob([bytes], { type: "application/octet-stream" }));
      const link = document.createElement("a");
      link.href = url;
      link.download = filename;
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 30000);
    });
    button.hidden = false;
  }
}

function watch(): void {
  if (watching) return;
  watching = true;
  let theme = document.documentElement.dataset.theme;
  new MutationObserver(() => {
    const next = document.documentElement.dataset.theme;
    if (theme === next) return;
    theme = next;
    for (const block of active.keys()) {
      if (block.hasAttribute("data-kumbuka-theme-sensitive")) remove(block);
    }
    void renderPluginModules();
  }).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
  new MutationObserver(() => {
    for (const block of active.keys()) if (!block.isConnected) remove(block);
    for (const block of deferred.keys())
      if (!block.isConnected) cancelDeferred(block);
  }).observe(document.body, { childList: true, subtree: true });
}
export async function renderPluginModules(
  root: Root = document,
): Promise<void> {
  setupPluginDownloads(root);
  const blocks = [
    ...root.querySelectorAll<HTMLElement>(
      "[data-kumbuka-plugin][data-kumbuka-module]",
    ),
  ];
  if (!blocks.length && !active.size && !deferred.size) return;
  watch();
  const enabled = modules();
  const find = (block: HTMLElement) =>
    enabled.find(
      (m) =>
        m.plugin_id === block.dataset.kumbukaPlugin &&
        m.module_id === block.dataset.kumbukaModule,
    );
  for (const [block, state] of active)
    if (!block.isConnected || find(block)?.digest !== state.version)
      remove(block);
  for (const [block, module] of deferred)
    if (!block.isConnected || find(block)?.digest !== module.digest)
      cancelDeferred(block);
  await Promise.all(
    blocks.map((block) => {
      const module = find(block);
      if (!module) return Promise.resolve();
      return (
        active.get(block)?.ready ||
        (deferred.has(block) ? Promise.resolve() : mountWhenNear(block, module))
      );
    }),
  );
}

function themeColors(): Record<string, string> {
  const style = getComputedStyle(document.documentElement);
  const result: Record<string, string> = {};
  for (const name of [
    "text",
    "text-secondary",
    "text-tertiary",
    "surface",
    "surface-elevated",
    "surface-hover",
    "border",
    "border-strong",
    "border-subtle",
    "muted",
    "accent",
    "accent-secondary",
    "accent-soft",
    "success",
    "warning",
    "danger",
    "background",
  ]) {
    const value = style.getPropertyValue("--" + name).trim();
    if (CSS.supports("color", value)) result[name] = value;
  }
  return result;
}

// Normalize relative links before crossing document origins. Only same-origin
// raster image bytes are transferred; unavailable resources keep the native
// fallback visible instead of expanding the frame's network permissions.
async function prepareHTML(
  source: HTMLElement,
  signal: AbortSignal,
): Promise<string> {
  const copy = source.cloneNode(true) as HTMLElement;
  for (const link of copy.querySelectorAll<HTMLAnchorElement>("a[href]"))
    link.href = link.href;
  const images = copy.querySelectorAll<HTMLImageElement>("img");
  if (images.length > 32) throw new Error("Too many images");
  for (const image of images) {
    signal.throwIfAborted();
    const url = new URL(image.src, location.href);
    image.removeAttribute("srcset");
    if (url.protocol === "data:") continue;
    if (url.origin !== location.origin)
      throw new Error("Image unavailable in sandbox");
    const response = await fetch(url, {
      credentials: "same-origin",
      redirect: "error",
      signal: AbortSignal.any([signal, AbortSignal.timeout(5000)]),
    });
    if (!response.ok) throw new Error("Image unavailable");
    const blob = await rasterBlob(response);
    if (
      blob.size > 512000 ||
      !/^image\/(png|jpeg|gif|webp|avif|bmp)$/.test(blob.type)
    )
      throw new Error("Unsupported image");
    image.src = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result));
      reader.onerror = reject;
      reader.readAsDataURL(blob);
    });
  }
  // Tasks validates its fallback root before reading the sanitized metadata
  // below it. Preserve both the legacy single-task root and the current task
  // list root while keeping the established inner HTML contract for all other
  // browser modules.
  const html = copy.matches(".kumbuka-task-fallback, .kumbuka-task-list")
    ? copy.outerHTML
    : copy.innerHTML;
  if (html.length > 1_000_000) throw new Error("HTML input too large");
  return html;
}

async function rasterBlob(response: Response): Promise<Blob> {
  const type = response.headers.get("Content-Type")?.split(";", 1)[0] || "";
  if (!/^image\/(png|jpeg|gif|webp|avif|bmp)$/.test(type) || !response.body)
    throw new Error("Unsupported image");
  const reader = response.body.getReader();
  const parts: Uint8Array<ArrayBuffer>[] = [];
  let size = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.length;
      if (size > 512000) throw new Error("Image too large");
      parts.push(new Uint8Array(value));
    }
  } finally {
    await reader.cancel();
    reader.releaseLock();
  }
  return new Blob(parts, { type });
}
