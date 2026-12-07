import { useContext, useEffect, useState } from "react";
import { useTheme } from "../../ThemeContext";
import { type FileLinkTarget, getValidationStatus, requestValidation, retain, subscribe } from "../../utils/fileLinks";
import { ContainerContext } from "./containerContext";

export interface FileLinkOpenDetail {
  channelId: string;
  target: FileLinkTarget;
  line: number | null;
  /** The last line of a range to select, from line; absent for one line. */
  endLine?: number | null;
  /** Open as a kept tab rather than the preview tab. */
  pin?: boolean;
}

export interface FileLinkProps {
  channelId: string;
  raw: string;
  line: number | null;
  /** The last line of the range the link names, from line. */
  endLine?: number | null;
  /** The path to look up, when it differs from raw: raw joined to the dir
   * a shell command moved to. */
  checkPath?: string;
  /** What the link reads, when it isn't raw and its line: a markdown
   * link's text. */
  label?: string;
}

export function FileLink({ channelId, raw, line, endLine, checkPath, label }: FileLinkProps) {
  const { colors } = useTheme();
  const containerId = useContext(ContainerContext);
  const path = checkPath ?? raw;
  const [status, setStatus] = useState(() => getValidationStatus(channelId, path, containerId));

  useEffect(() => {
    const release = retain(channelId, path, containerId);
    requestValidation(channelId, path, containerId);
    const unsub = subscribe(channelId, () => {
      setStatus(getValidationStatus(channelId, path, containerId));
    });
    setStatus(getValidationStatus(channelId, path, containerId));
    return () => {
      unsub();
      release();
    };
  }, [channelId, path, containerId]);

  const display = label ?? (line ? `${raw}:${line}${endLine ? `-${endLine}` : ""}` : raw);

  if (status.kind !== "valid") {
    // Render as plain text while pending/unknown/invalid — keeps layout stable.
    return <span>{display}</span>;
  }

  const handleClick = (e: React.MouseEvent) => {
    e.preventDefault();
    const detail: FileLinkOpenDetail = { channelId, target: status.target, line, ...(line && endLine ? { endLine } : {}) };
    window.dispatchEvent(new CustomEvent<FileLinkOpenDetail>("loop:open-file", { detail }));
  };

  return (
    <a href="#" onClick={handleClick} style={{ color: colors.active, textDecoration: "underline", cursor: "pointer" }}>
      {display}
    </a>
  );
}
