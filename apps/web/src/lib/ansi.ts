type AnsiSpan = { text: string; className: string };

const colors = [
  "text-muted-foreground",
  "text-red",
  "text-green",
  "text-orange",
  "text-primary",
  "text-primary",
  "text-primary",
  "text-foreground",
];

// CSI can end in any final byte, and OSC ends at BEL or ST. Only SGR changes the text style.
// eslint-disable-next-line no-control-regex
const controls = /(?:\x1b\[|\x9b)([0-?]*)([ -/]*)([@-~])|(?:\x1b\]|\x9d)[\s\S]*?(?:\x07|\x1b\\|\x9c|$)/g;

export function parseAnsi(text: string): AnsiSpan[] {
  const spans: AnsiSpan[] = [];
  let start = 0;
  let color = "";
  let bold = false;
  let dim = false;
  let italic = false;
  let underline = false;

  function append(value: string) {
    if (!value) return;

    const className = [
      color,
      bold && "font-semibold",
      dim && "opacity-70",
      italic && "italic",
      underline && "underline",
    ]
      .filter(Boolean)
      .join(" ");

    const previous = spans.at(-1);

    if (previous?.className === className) previous.text += value;
    else spans.push({ text: value, className });
  }

  for (const match of text.matchAll(controls)) {
    const [sequence, params, intermediate, final] = match;
    const end = match.index;

    append(text.slice(start, end));
    start = end + sequence.length;

    if (final !== "m" || intermediate || !/^[\d;:]*$/.test(params)) continue;

    const codes = params.split(";").map(Number);

    for (let i = 0; i < codes.length; i++) {
      const code = codes[i];

      if (code >= 30 && code <= 37) color = colors[code - 30];
      else if (code >= 90 && code <= 97) color = colors[code - 90];
      else if (code === 0) {
        color = "";
        bold = dim = italic = underline = false;
      } else if (code === 1) bold = true;
      else if (code === 2) dim = true;
      else if (code === 3) italic = true;
      else if (code === 4) underline = true;
      else if (code === 22) bold = dim = false;
      else if (code === 23) italic = false;
      else if (code === 24) underline = false;
      else if (code === 39) color = "";
      else if (code === 38 || code === 48 || code === 58) {
        // Skip extended color values instead of reading their numbers as style changes.
        if (codes[i + 1] === 5) i += 2;
        else if (codes[i + 1] === 2) i += 4;
      }
    }
  }

  append(text.slice(start));

  return spans;
}
