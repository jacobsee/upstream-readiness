// Whitespace and conflict-hunk helpers for the conflict editor. Plain
// functions over strings, so the editor, the toolbar and the save path
// all agree on what they see.

// ── indentation ───────────────────────────────────────────────────────────────

export function isGo(path) {
  return /\.go$/i.test(path ?? "");
}

// Files whose syntax requires tab indentation, whatever the sides say.
function tabsRequired(path) {
  const base = (path ?? "").split("/").pop();
  return isGo(path) || /^(GNU)?[Mm]akefile$/.test(base) || /\.mk$/.test(base) || base === "go.mod" || base === "go.work";
}

// detectIndent picks the indent unit new lines should get: a tab, or N
// spaces. Go and make files always use tabs; anything else follows the
// majority of indented lines in sample (the upstream side, normally).
export function detectIndent(path, sample) {
  if (tabsRequired(path)) return "\t";
  let tabs = 0;
  let spaces = 0;
  const widths = {};
  for (const line of (sample ?? "").split("\n")) {
    if (line.startsWith("\t")) tabs++;
    else {
      const n = /^ +/.exec(line)?.[0].length ?? 0;
      if (n > 0 && line.trim()) {
        spaces++;
        widths[n] = (widths[n] ?? 0) + 1;
      }
    }
  }
  if (tabs > spaces) return "\t";
  if (spaces === 0) return "  "; // nothing indented to learn from
  // The smallest width that most indented lines are a multiple of.
  for (const unit of [4, 2]) {
    let fit = 0;
    for (const [w, c] of Object.entries(widths)) if (Number(w) % unit === 0) fit += c;
    if (fit / spaces >= 0.9) return " ".repeat(unit);
  }
  return "  ";
}

export function describeIndent(ws) {
  if (ws === "") return "no indentation";
  const tabs = (ws.match(/\t/g) ?? []).length;
  const spaces = ws.length - tabs;
  const parts = [];
  if (tabs) parts.push(`${tabs} tab${tabs === 1 ? "" : "s"}`);
  if (spaces) parts.push(`${spaces} space${spaces === 1 ? "" : "s"}`);
  return parts.join(" + ");
}

const leadingWS = (line) => /^[ \t]*/.exec(line)[0];

// indentVariants maps each line's content (whitespace stripped at both
// ends) to every leading whitespace it has on any side of the conflict.
export function indentVariants(...sides) {
  const m = new Map();
  for (const side of sides) {
    if (side == null) continue;
    for (const line of side.split("\n")) {
      const t = line.trim();
      if (t.length < 2) continue; // "}", ")" - too common to say anything
      if (!m.has(t)) m.set(t, new Set());
      m.get(t).add(leadingWS(line));
    }
  }
  return m;
}

const MARKER = /^(<{7}( |$)|\|{7}( |$)|={7}$|>{7}( |$))/;

// indentDrift finds lines of text whose content appears on a side of the
// conflict but whose indentation matches none of the sides - the usual
// damage from pasting between panes or retyping a line. Also flags
// spaces before a tab in leading whitespace. Each finding names the
// line (1-based) and the indentations it could take instead.
export function indentDrift(text, variants) {
  const out = [];
  const lines = text.split("\n");
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (MARKER.test(line)) continue;
    const lead = leadingWS(line);
    if (/ \t/.test(lead)) {
      out.push({ line: i + 1, lead, options: [], message: "Spaces before a tab in the indentation." });
      continue;
    }
    const v = variants.get(line.trim());
    if (!v || v.has(lead)) continue;
    const options = [...v];
    out.push({
      line: i + 1,
      lead,
      options,
      message:
        `Indented with ${describeIndent(lead)}; every version of this line in the conflict uses ` +
        options.map(describeIndent).join(" or ") + ".",
    });
  }
  return out;
}

// fixIndentDrift rewrites every drifted line that has exactly one
// indentation on the sides to that indentation. Ambiguous lines are
// left for a human.
export function fixIndentDrift(text, variants) {
  const fixes = new Map();
  for (const d of indentDrift(text, variants)) if (d.options.length === 1) fixes.set(d.line, d.options[0]);
  if (fixes.size === 0) return { text, fixed: 0 };
  const lines = text.split("\n").map((l, i) => (fixes.has(i + 1) ? fixes.get(i + 1) + l.slice(leadingWS(l).length) : l));
  return { text: lines.join("\n"), fixed: fixes.size };
}

// ── conflict hunks ────────────────────────────────────────────────────────────

// parseHunks finds git conflict regions, as 1-based line numbers:
//   start  <<<<<<< ours
//   base   ||||||| base        (diff3 only)
//   sep    =======
//   end    >>>>>>> theirs
// An unterminated region is not a hunk.
export function parseHunks(lines) {
  const hunks = [];
  let cur = null;
  for (let i = 0; i < lines.length; i++) {
    const t = lines[i];
    const n = i + 1;
    if (/^<{7}( |$)/.test(t)) cur = { start: n };
    else if (cur && cur.sep == null && cur.base == null && /^\|{7}( |$)/.test(t)) cur.base = n;
    else if (cur && cur.sep == null && /^={7}$/.test(t)) cur.sep = n;
    else if (cur && cur.sep != null && /^>{7}( |$)/.test(t)) {
      cur.end = n;
      hunks.push(cur);
      cur = null;
    }
  }
  return hunks;
}

// hunkSides returns the lines of each side of a hunk.
export function hunkSides(lines, h) {
  const range = (a, b) => lines.slice(a, b - 1); // lines strictly between 1-based a and b
  return {
    ours: range(h.start, h.base ?? h.sep),
    base: h.base != null ? range(h.base, h.sep) : [],
    theirs: range(h.sep, h.end),
  };
}

export const HUNK_PICKS = [
  { key: "ours", label: "Take upstream" },
  { key: "theirs", label: "Take fork" },
  { key: "both", label: "Both (upstream first)" },
  { key: "both-rev", label: "Both (fork first)" },
];

// resolveHunkChange is the edit that replaces the hunk starting on
// 1-based line `start` of text with the picked side(s): { from, to,
// insert } as character offsets, or null when no hunk starts there.
export function resolveHunkChange(text, start, pick) {
  const lines = text.split("\n");
  const h = parseHunks(lines).find((x) => x.start === start);
  if (!h) return null;
  const chosen = pickLines(hunkSides(lines, h), pick);
  const offset = (n) => lines.slice(0, n - 1).reduce((acc, l) => acc + l.length + 1, 0); // start of 1-based line n
  let from = offset(h.start);
  let to = offset(h.end) + lines[h.end - 1].length;
  let insert = chosen.join("\n");
  if (h.end < lines.length) {
    to += 1; // the newline after the closing marker
    if (chosen.length) insert += "\n";
  } else if (!chosen.length && from > 0) {
    from -= 1; // last line of the file: take the newline before instead
  }
  return { from, to, insert };
}

export function pickLines(sides, pick) {
  switch (pick) {
    case "ours":
      return sides.ours;
    case "theirs":
      return sides.theirs;
    case "both":
      return [...sides.ours, ...sides.theirs];
    case "both-rev":
      return [...sides.theirs, ...sides.ours];
    default:
      return null;
  }
}
