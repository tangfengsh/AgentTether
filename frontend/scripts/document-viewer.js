import { getDocument } from "pdfjs-dist/legacy/build/pdf.mjs";
import { WorkerMessageHandler } from "pdfjs-dist/legacy/build/pdf.worker.mjs";
import { read, utils } from "@e965/xlsx";

// PDF.js can use this local handler without fetching a worker or external data.
globalThis.pdfjsWorker = { WorkerMessageHandler };
const main = document.querySelector("main");
const status = document.querySelector("p");
const bytes = Uint8Array.from(atob(document.querySelector("template").content.textContent), c => c.charCodeAt(0));

async function pdf() {
  const doc = await getDocument({ data: bytes, isEvalSupported: false, useWorkerFetch: false,
    disableFontFace: true, maxImageSize: 16_000_000 }).promise;
  let current = 0;
  const controls = document.querySelector("nav");
  controls.hidden = false;
  const [prev, next] = controls.querySelectorAll("button");
  async function show(number) {
    prev.disabled = next.disabled = true;
    const page = await doc.getPage(number);
    const size = page.getViewport({ scale: 1 });
    const viewport = page.getViewport({ scale: Math.min(2, 3000 / Math.max(size.width, size.height)) });
    const canvas = document.createElement("canvas");
    canvas.width = viewport.width;
    canvas.height = viewport.height;
    await page.render({ canvas, viewport }).promise;
    main.replaceChildren(canvas);
    current = number;
    status.textContent = current + " / " + doc.numPages;
    prev.disabled = current === 1;
    next.disabled = current === doc.numPages;
    page.cleanup();
    window.scrollTo(0, 0);
  }
  prev.onclick = () => show(current - 1).catch(failed);
  next.onclick = () => show(current + 1).catch(failed);
  await show(1);
}

function workbook() {
  const book = read(bytes, { type: "array", sheetRows: 501, cellHTML: false, cellFormula: false });
  const select = document.querySelector("select");
  for (const [i,name] of book.SheetNames.entries()) {
    if (!book.Workbook?.Sheets?.[i]?.Hidden) select.add(new Option(name, name));
  }
  if (!select.options.length) throw new Error();
  select.hidden = false;
  select.onchange = () => {
    const sheet = book.Sheets[select.value];
    const range = utils.decode_range(sheet["!ref"] || "A1");
    const clipped = range.e.r >= 500 || range.e.c >= 64 || sheet["!fullref"];
    range.e.r = Math.min(range.e.r,499);
    range.e.c = Math.min(range.e.c,63);
    const table = document.createElement("table");
    for (let r = range.s.r; r <= range.e.r; r++) {
      const row = table.insertRow();
      for (let c = range.s.c; c <= range.e.c; c++) {
        const cell = sheet[utils.encode_cell({ r,c })];
        row.insertCell().textContent = cell ? utils.format_cell(cell) : "";
      }
    }
    main.replaceChildren(table);
    status.textContent = clipped ? "仅预览前 500 行、64 列" : "";
  };
  select.onchange();
}
function failed() {
  status.textContent = "无法预览，请检查文件是否已加密或损坏。";
}
Promise.resolve().then(document.body.dataset.kind === "pdf" ? pdf : workbook).catch(failed);
