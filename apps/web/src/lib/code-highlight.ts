import { parse } from "sugar-high/core";
import { lang, languages } from "sugar-high/lang";

const aliases = new Map([
  ["console", "shell"],
  ["shellscript", "shell"],
  ["h", "c"],
  ["hpp", "cpp"],
  ["hh", "cpp"],
  ["hxx", "cpp"],
  ["less", "css"],
]);

export function highlightCode(text: string, language = "") {
  const name = language.trim().toLowerCase().replace(/^\./, "");
  const id = lang(aliases.get(name) ?? name);
  const config = languages.find((entry) => entry.id === id)?.config;

  return config && id !== "plaintext" ? parse(text, config).lines : null;
}
