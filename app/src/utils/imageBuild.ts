// The start of a failed run's notice (runErrorNotice in the orchestrator),
// and the errors in it that a rebuild of the named image fixes (awaitImage
// and BuildMissing in internal/container).
const RUN_FAILED = "⚠️ The run failed:\n";
const IMAGE_ERROR = /\bimage (\S+) (?:is out of date:|failed to build:)/;

/** The image whose failed or missing rebuild a chat message says stopped the run, or null. */
export function failedImageIn(content: string): string | null {
  return content.startsWith(RUN_FAILED) ? (IMAGE_ERROR.exec(content)?.[1] ?? null) : null;
}

/** The image ref as the daemon lists it: with a tag, latest by default. */
export function normalizeImageRef(image: string): string {
  return image.includes(":") ? image : `${image}:latest`;
}
