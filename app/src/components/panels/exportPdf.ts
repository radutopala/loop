// Exports a Markdown file's rendered preview as a PDF: the daemon prints the
// HTML in a headless Chrome and streams the PDF back, saved as a download.

import { apiFetch, getApiUrl } from "../../api/api";

/** The PDF's name: the file's, without its extension. */
export function pdfTitle(relPath: string): string {
  const name = relPath.slice(relPath.lastIndexOf("/") + 1);
  const dot = name.lastIndexOf(".");
  return dot > 0 ? name.slice(0, dot) : name;
}

/** Has the daemon print the rendered (sanitized) Markdown and returns the PDF. */
export async function renderPdf(name: string, html: string): Promise<Blob> {
  const res = await apiFetch(`${getApiUrl()}/api/pdf`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name, html }),
  });
  if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
  return res.blob();
}

/** Saves blob as a download named filename. */
export function saveBlob(blob: Blob, filename: string, doc: Document = document): void {
  const url = URL.createObjectURL(blob);
  const a = doc.createElement("a");
  a.href = url;
  a.download = filename;
  a.style.display = "none";
  doc.body.appendChild(a);
  a.click();
  a.remove();
  // The click starts the download from the URL; it's read by then.
  setTimeout(() => URL.revokeObjectURL(url), 0);
}

/** Exports the preview of the Markdown file at relPath as "<name>.pdf". */
export async function exportMarkdownPdf(relPath: string, html: string, doc: Document = document): Promise<void> {
  const name = pdfTitle(relPath);
  saveBlob(await renderPdf(name, html), `${name}.pdf`, doc);
}
