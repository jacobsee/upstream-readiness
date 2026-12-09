// CodeEditor: a CodeMirror 6 editor (One Dark theme) for the conflict
// resolver. Bundled into this plugin's MFE - not shared with the shell.
//
//   <CodeEditor value path onChange readOnly height
//               indent showWhitespace compareTo lint />
//
// `path` picks syntax highlighting by file extension. Conflict regions
// are tinted: the upstream ("ours") side green, the fork ("theirs")
// side blue, a diff3 base section grey, and the marker lines red, so an
// unresolved hunk is obvious at a glance. When editable, each hunk gets
// a bar of buttons that replace it with one side or both, so resolving
// never means hand-deleting marker lines.
//
// Whitespace: `indent` is the unit Enter / Tab / auto-indent insert ("\t"
// or N spaces); Tab indents instead of leaving the editor (Esc, then Tab,
// moves focus on). `showWhitespace` draws tabs as arrows and spaces as
// dots; trailing whitespace is always marked.
//
// `compareTo` (a string, or null) shows the document as an inline diff
// against that text, collapsing unchanged stretches. `lint(view)` returns
// CodeMirror diagnostics (or a promise of them); it is re-run after edits.

import { useEffect, useRef } from "react";
import { basicSetup } from "codemirror";
import { EditorState, Compartment, StateField } from "@codemirror/state";
import {
  Decoration,
  EditorView,
  WidgetType,
  highlightTrailingWhitespace,
  highlightWhitespace,
  keymap,
} from "@codemirror/view";
import { indentUnit } from "@codemirror/language";
import { indentWithTab } from "@codemirror/commands";
import { linter, lintGutter } from "@codemirror/lint";
import { unifiedMergeView } from "@codemirror/merge";
import { oneDark } from "@codemirror/theme-one-dark";
import { go } from "@codemirror/lang-go";
import { json } from "@codemirror/lang-json";
import { yaml } from "@codemirror/lang-yaml";
import { markdown } from "@codemirror/lang-markdown";
import { HUNK_PICKS, parseHunks, resolveHunkChange } from "./whitespace.js";

function languageFor(path) {
  const p = (path ?? "").toLowerCase();
  if (p.endsWith(".go")) return go();
  if (p.endsWith(".json")) return json();
  if (p.endsWith(".yaml") || p.endsWith(".yml")) return yaml();
  if (p.endsWith(".md") || p.endsWith(".markdown")) return markdown();
  return [];
}

function docLines(doc) {
  const lines = [];
  for (let i = 1; i <= doc.lines; i++) lines.push(doc.line(i).text);
  return lines;
}

// ── conflict hunks: tint + resolve buttons ────────────────────────────────────

const markerLine = Decoration.line({ class: "cm-conflict-marker" });
const oursLine = Decoration.line({ class: "cm-conflict-ours" });
const baseLine = Decoration.line({ class: "cm-conflict-base" });
const theirsLine = Decoration.line({ class: "cm-conflict-theirs" });

// Replace the hunk starting on 1-based line `start` with the picked side(s).
function resolveHunk(view, start, pick) {
  const change = resolveHunkChange(view.state.doc.toString(), start, pick);
  if (!change) return;
  view.dispatch({ changes: change, userEvent: "input.resolve", scrollIntoView: true });
  view.focus();
}

class HunkBar extends WidgetType {
  constructor(start, index, total) {
    super();
    this.start = start;
    this.index = index;
    this.total = total;
  }
  eq(o) {
    return o.start === this.start && o.index === this.index && o.total === this.total;
  }
  toDOM(view) {
    const bar = document.createElement("div");
    bar.className = "cm-hunk-bar";
    const title = document.createElement("span");
    title.textContent = `Conflict ${this.index + 1} of ${this.total}:`;
    bar.append(title);
    for (const p of HUNK_PICKS) {
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = p.label;
      b.onmousedown = (e) => e.preventDefault(); // keep the editor's selection
      b.onclick = () => resolveHunk(view, this.start, p.key);
      bar.append(b);
    }
    return bar;
  }
  ignoreEvent() {
    return true;
  }
}

function hunkDecorations(state, withBars) {
  const doc = state.doc;
  const lines = docLines(doc);
  const hunks = parseHunks(lines);
  const ranges = [];
  hunks.forEach((h, i) => {
    const first = doc.line(h.start);
    if (withBars) ranges.push(Decoration.widget({ widget: new HunkBar(h.start, i, hunks.length), block: true, side: -1 }).range(first.from));
    for (let n = h.start; n <= h.end; n++) {
      const line = doc.line(n);
      let deco;
      if (n === h.start || n === h.base || n === h.sep || n === h.end) deco = markerLine;
      else if (n < (h.base ?? h.sep)) deco = oursLine;
      else if (n < h.sep) deco = baseLine;
      else deco = theirsLine;
      ranges.push(deco.range(line.from));
    }
  });
  return Decoration.set(ranges, true);
}

// Block widgets must come from a state field, not a view plugin.
function conflictField(withBars) {
  return StateField.define({
    create: (state) => hunkDecorations(state, withBars),
    update: (deco, tr) => (tr.docChanged ? hunkDecorations(tr.state, withBars) : deco),
    provide: (f) => EditorView.decorations.from(f),
  });
}

const conflictTheme = EditorView.theme({
  ".cm-conflict-marker": { backgroundColor: "rgba(224, 108, 117, 0.28)", fontWeight: "bold" },
  ".cm-conflict-ours": { backgroundColor: "rgba(152, 195, 121, 0.14)" },
  ".cm-conflict-base": { backgroundColor: "rgba(171, 178, 191, 0.10)" },
  ".cm-conflict-theirs": { backgroundColor: "rgba(97, 175, 239, 0.14)" },
  ".cm-hunk-bar": {
    display: "flex",
    gap: "6px",
    alignItems: "center",
    padding: "3px 6px",
    fontFamily: "var(--pf-t--global--font--family--body, sans-serif)",
    fontSize: "11px",
    color: "#abb2bf",
    backgroundColor: "#2c313a",
    borderTop: "1px solid #3b4048",
  },
  ".cm-hunk-bar button": {
    font: "inherit",
    color: "#d7dae0",
    background: "#3b4048",
    border: "1px solid #4b5263",
    borderRadius: "3px",
    padding: "1px 6px",
    cursor: "pointer",
  },
  ".cm-hunk-bar button:hover": { background: "#4b5263" },
  ".cm-trailingSpace": { backgroundColor: "rgba(224, 108, 117, 0.35)" },
});

// ── component ─────────────────────────────────────────────────────────────────

export function CodeEditor({
  value,
  path,
  onChange,
  readOnly = false,
  height = 420,
  indent = "\t",
  showWhitespace = false,
  compareTo = null,
  lint = null,
}) {
  const host = useRef(null);
  const view = useRef(null);
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;
  const lintRef = useRef(lint);
  lintRef.current = lint;
  const lang = useRef(new Compartment());
  const unit = useRef(new Compartment());
  const ws = useRef(new Compartment());
  const cmp = useRef(new Compartment());

  // Create the editor once per mount.
  useEffect(() => {
    const v = new EditorView({
      parent: host.current,
      state: EditorState.create({
        doc: value ?? "",
        extensions: [
          readOnly ? [] : keymap.of([indentWithTab]),
          basicSetup,
          oneDark,
          conflictTheme,
          conflictField(!readOnly),
          highlightTrailingWhitespace(),
          lang.current.of(languageFor(path)),
          unit.current.of(indentUnit.of(indent)),
          ws.current.of(showWhitespace ? highlightWhitespace() : []),
          cmp.current.of(mergeExt(compareTo)),
          readOnly ? [] : [lintGutter(), linter((v) => (lintRef.current ? lintRef.current(v) : []), { delay: 600 })],
          EditorState.readOnly.of(readOnly),
          EditorView.editable.of(!readOnly),
          EditorView.theme({
            "&": { height: `${height}px`, fontSize: "12px", borderRadius: "4px" },
            ".cm-scroller": { fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace" },
          }),
          EditorView.updateListener.of((u) => {
            if (u.docChanged && onChangeRef.current) onChangeRef.current(u.state.doc.toString());
          }),
        ],
      }),
    });
    view.current = v;
    return () => {
      v.destroy();
      view.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [readOnly, height]);

  // Accept content replaced from outside ("Use rerere suggestion",
  // "Format", …) without fighting the user's own typing.
  useEffect(() => {
    const v = view.current;
    if (!v) return;
    const cur = v.state.doc.toString();
    const next = value ?? "";
    if (cur !== next) v.dispatch({ changes: { from: 0, to: cur.length, insert: next } });
  }, [value]);

  useEffect(() => {
    view.current?.dispatch({ effects: lang.current.reconfigure(languageFor(path)) });
  }, [path]);
  useEffect(() => {
    view.current?.dispatch({ effects: unit.current.reconfigure(indentUnit.of(indent)) });
  }, [indent]);
  useEffect(() => {
    view.current?.dispatch({ effects: ws.current.reconfigure(showWhitespace ? highlightWhitespace() : []) });
  }, [showWhitespace]);
  useEffect(() => {
    view.current?.dispatch({ effects: cmp.current.reconfigure(mergeExt(compareTo)) });
  }, [compareTo]);

  return <div ref={host} style={{ border: "1px solid #3b4048", borderRadius: 4, overflow: "hidden" }} />;
}

function mergeExt(original) {
  if (original == null) return [];
  return unifiedMergeView({
    original,
    mergeControls: false,
    highlightChanges: true,
    syntaxHighlightDeletions: true,
    collapseUnchanged: { margin: 3, minSize: 8 },
  });
}
