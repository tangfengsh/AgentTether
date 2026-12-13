const reportHost = String.raw`localhost|\[[a-f0-9:]+\]|(?:[0-9]{1,3}\.){3}[0-9]{1,3}`;
const reportURLChars = String.raw`[^\s<>\[\]()（）。，、；！？"'\x60]`;
const reportPath = String.raw`(?:[/?#]${reportURLChars}*)?`;
const httpReport = String.raw`http:\/\/(?:${reportHost}):[0-9]+${reportURLChars}*`;
const loopbackHost = /^(localhost|0\.0\.0\.0|127\.0\.0\.1|\[::1\])$/;
const lanHost = /^(10\.|172\.(?:1[6-9]|2[0-9]|3[01])\.|192\.168\.|\[f[cd][0-9a-f]{2}:)/;
const label = String.raw`[^\]\n]+`;
const visualizationStart = "\uE200visualize\uE202";
const visualizationBody = String.raw`[^\uE201\r\n]+`;
const visualizationEnd = "\uE201";
const visualizationMarker = new RegExp(`^${visualizationStart}(${visualizationBody})${visualizationEnd}$`);
const filePrefix = String.raw`(?:file:\/\/(?:localhost)?\/|[A-Za-z]:[\\/]|\/|\.{1,2}[\\/])`;
const boundary = String.raw`[\s(<"'（【：，；]`;
const fileTail = String.raw`[^\s<>\[\]()（）。，、；！？"'\x60]`;
const location = String.raw`(?::[0-9]+(?::[0-9]+)?|#[^\s<>\[\]()（）。，、；！？"'\x60]+)?`;
const bareFile = String.raw`${filePrefix}${fileTail}*\.[A-Za-z0-9]{1,16}${location}`;
const namedLink = String.raw`\[(${label})\]\((?:<([^<>\r\n]+)>|([^()\r\n]+))\)`;
const namedSpan = String.raw`\[${label}\]\((?:<[^<>\r\n]+>|[^()\r\n]+)\)`;
const reportSpans = String.raw`${visualizationStart}${visualizationBody}${visualizationEnd}|${namedSpan}|<${httpReport}>|${httpReport}|<${filePrefix}[^<>\r\n]+>|(?:^|${boundary})${bareFile}`;
const namedReportLink = new RegExp(`^${namedLink}$`);
const plainReportLink = new RegExp(String.raw`^http:\/\/(${reportHost}):([0-9]+)${reportPath}$`, "i");
const plainFileLink = new RegExp(`^(${boundary}?)(${bareFile})$`, "i");
const localFilePrefix = new RegExp(`^${filePrefix}`, "i");
const relativeFile = new RegExp(String.raw`^[^:#?<>\r\n]+\.[A-Za-z0-9]{1,16}${location}$`);

export const messageSpans = new RegExp(String.raw`(\*\*[^*\n]+\*\*|\x60[^\x60\n]+\x60|${reportSpans})`, "gi");
const reportReferences = new RegExp(String.raw`\x60[^\x60\n]+\x60|${reportSpans}`, "gi");
const imageOrCode = new RegExp(String.raw`\x60[^\x60\r\n]*\x60|!${namedSpan}`, "g");

export type ReportTarget =
  | { url: string; artifact?: never; localFile?: never }
  | { artifact: string; url?: never; localFile?: never }
  | { localFile: string; url?: never; artifact?: never };
export type ReportLink = ReportTarget & { label: string; leading?: string };

const reportImageExtension = /\.(?:png|jpe?g|webp|gif|avif|bmp|svg)$/i;

export function isHarmonyPackage(target: ReportTarget) {
  if (!target.localFile) return false;
  let file = target.localFile.split("#", 1)[0] ?? "";
  try { file = decodeURIComponent(file); } catch { /* Keep literal filenames. */ }
  return /\.hap(?::[0-9]+(?::[0-9]+)?)?$/i.test(file);
}

export function isReportImage(target: ReportTarget) {
  if (target.url) {
    try { return reportImageExtension.test(new URL(target.url).pathname); }
    catch { return false; }
  }
  return reportImageExtension.test(target.localFile?.split("#", 1)[0] ?? "");
}

export function messageImageParts(text: string): (string | ReportLink)[] {
  const parts: (string | ReportLink)[] = [];
  let offset = 0;
  for (const match of text.matchAll(imageOrCode)) {
    if (!match[0].startsWith("!")) continue;
    const image = parseReportLink(match[0].slice(1));
    if (!image || (!image.url && !/\.(png|jpe?g|webp|gif)(?:#.*)?$/i.test(image.localFile ?? ""))) continue;
    if (match.index > offset) parts.push(text.slice(offset, match.index));
    parts.push(image);
    offset = match.index + match[0].length;
  }
  if (offset < text.length) parts.push(text.slice(offset));
  return parts;
}

export function hasReportReference(text?: string) {
  if (!text) return false;
  for (const span of text.matchAll(reportReferences)) {
    if (parseReportLink(span[0])) return true;
  }
  return false;
}

export function parseReportLink(span: string): ReportLink | undefined {
  const marker = visualizationMarker.exec(span);
  if (marker) {
    try {
      const { path, title } = JSON.parse(marker[1]!) as { path?: unknown; title?: unknown };
      if (typeof path === "string" && /^(?:[A-Za-z]:[\\/]|\/).+\.html?$/i.test(path)) {
        return { artifact: path, label: typeof title === "string" && title.trim() ? title.trim() : "打开报告" };
      }
    } catch { /* Malformed visualization markers remain part of the original message. */ }
    return;
  }
  const named = namedReportLink.exec(span);
  const bare = plainFileLink.exec(span);
  const wrapped = (span.startsWith("`") && span.endsWith("`")) || (span.startsWith("<") && span.endsWith(">"));
  const value = (named?.[2] ?? named?.[3] ?? bare?.[2] ?? (wrapped ? span.slice(1, -1) : span)).trim();
  const address = value.replace(/[.,;!?]+$/, "");
  const report = plainReportLink.exec(address);
  if (report && Number(report[2]) > 0) {
    try {
      const url = new URL(address);
      const host = url.hostname;
      if ((report[1]!.toLowerCase() === host || host.startsWith("[")) && (loopbackHost.test(host) || lanHost.test(host))) {
        return { label: named?.[1] ?? address, url: address };
      }
    } catch { /* A malformed address remains part of the original message. */ }
  }
  if (!value || value.startsWith("//") || (!localFilePrefix.test(value) && !(named && relativeFile.test(value)))) return;
  if (!named && !bare && !wrapped) return;
  const basename = value.split(/[/\\]/).at(-1) || value;
  return { label: named?.[1] ?? basename, localFile: value, leading: bare?.[1] };
}
