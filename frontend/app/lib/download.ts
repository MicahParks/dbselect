/** fileNameOf is a title as a file's name: what a file system refuses becomes "-", and a title left empty is fallback. */
export function fileNameOf(title: string, fallback: string): string {
  const name = title
    .replace(/[\u0000-\u001f\u007f<>:"/\\|?*]+/g, "-")
    .replace(/^[\s.]+|[\s.]+$/g, "");
  return name || fallback;
}

/** downloadFile hands the browser a file made on the page. In the desktop shell it opens the OS save dialog. */
export function downloadFile(filename: string, mime: string, content: string | Blob): void {
  const url = URL.createObjectURL(new Blob([content], { type: mime }));
  try {
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = filename;
    anchor.click();
  } finally {
    URL.revokeObjectURL(url);
  }
}
