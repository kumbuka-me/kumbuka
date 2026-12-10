// Pure Markdown syntax helpers shared by the visual editor and unit tests.

// Matches one Kumbuka inline construct without consuming surrounding Markdown.
export function matchKumbukaInlineSyntax(source: string): string | null {
  const macro = /^\{\{[^{}\n]+\}\}/.exec(source);
  const wiki = /^\[\[[^\]\n]+\]\]/.exec(source);

  if (macro) return macro[0];
  if (wiki) return wiki[0];
  return null;
}

// Matches an empty, source-backed fenced block without consuming adjacent Markdown.
export function matchSourceFence(source: string): string | null {
  const opening = /^ {0,3}(`{3,}|~{3,})[^\s`~]+[ \t]+source="(?:[^"\\\r\n]|\\.)+"[ \t]*\r?\n/.exec(source);
  if (!opening) return null;
  const rest = source.slice(opening[0].length);
  const closing = /^(?:[ \t]*\r?\n)* {0,3}(`{3,}|~{3,})[ \t]*(?=\r?\n|$)/.exec(rest);
  if (!closing || closing[1][0] !== opening[1][0] || closing[1].length < opening[1].length) return null;
  return opening[0] + closing[0];
}

// Matches one standalone Kumbuka directive line such as a table directive.
export function matchKumbukaBlockSyntax(source: string): string | null {
  const fence = matchSourceFence(source);
  if (fence) return fence;
  const match = /^\{[A-Za-z][A-Za-z0-9_-]*(?:[ \t]+[^{}\n]*)?\}(?=\n|$)/.exec(
    source,
  );

  return match?.[0] ?? null;
}

// Returns a compact human label for raw Kumbuka syntax shown in visual mode.
export function visualSyntaxLabel(raw: string): string {
  const trimmed = raw.trim();
  const fence = /^(`{3,}|~{3,})([^\s]+)[ \t]+source=/.exec(trimmed);
  if (fence) return "File source · " + fence[2];
  const macro = /^\{\{\s*([^\s}]+)/.exec(trimmed);
  if (macro) {
    const name = macro[1] || "macro";
    if (name === "status") return "Status";
    return "Macro · " + name;
  }

  const wiki = /^\[\[([^\]|]+)(?:\|([^\]]+))?\]\]$/.exec(trimmed);
  if (wiki) return (wiki[2] || wiki[1] || "Page").trim();

  const directive = /^\{\s*([^\s}]+)/.exec(trimmed);
  if (directive) {
    const name = directive[1] || "directive";
    if (name === "table") return "Table options";
    return "Directive · " + name;
  }

  return "Kumbuka syntax";
}
