import { marked, type Tokens } from "marked";
import type { ReactNode } from "react";

export type MessageTableData = {
  source: string;
  headers: string[];
  rows: string[][];
  align: Tokens.Table["align"];
};

export type MessageTableProps = { table: MessageTableData; renderCell: (text: string) => ReactNode };

export function tableCellHeading(text: string) {
  return text.replace(/^`([^`]+)`$|^\*\*([^*]+)\*\*$/g, "$1$2");
}

type MessageBlock =
  | { kind: "text"; text: string }
  | { kind: "code"; language: string; text: string }
  | ({ kind: "table" } & MessageTableData);

export function messageBlocks(text: string): MessageBlock[] {
  if (!text.includes("|") && !/^ {0,3}(?:`{3,}|~{3,})/m.test(text)) return [{ kind: "text", text }];
  let tokens: ReturnType<typeof marked.lexer>;
  try { tokens = marked.lexer(text); }
  catch { return [{ kind: "text", text }]; }

  const blocks: MessageBlock[] = [];
  let prose = "";
  const flush = () => {
    if (prose.trim()) blocks.push({ kind: "text", text: prose });
    prose = "";
  };
  for (const token of tokens) {
    if (token.type === "code" && token.codeBlockStyle !== "indented") {
      flush();
      const code = token as Tokens.Code;
      blocks.push({ kind: "code", language: code.lang?.trim().split(/\s+/, 1)[0] ?? "", text: code.text });
    } else if (token.type === "table") {
      flush();
      const table = token as Tokens.Table;
      blocks.push({ kind: "table", source: table.raw.trimEnd(), headers: table.header.map((cell) => cell.text),
        rows: table.rows.map((row) => row.map((cell) => cell.text)), align: table.align });
    } else {
      prose += token.raw;
    }
  }
  flush();
  return blocks;
}
