import { createContext, useContext, useState } from "react";
import type { ImageBuildFailure, ImageBuildStatusData } from "../types";
import { normalizeImageRef } from "../utils/imageBuild";

/** What the views that offer to rebuild an image share. */
export interface ImageBuilds {
  status: ImageBuildStatusData | null;
  /** Starts a rebuild of one image. */
  rebuild: (image: string) => Promise<void>;
  /** Opens a project's config in Settings, where its .loop/container is trusted. */
  openProjectTrust: (dirPath: string) => void;
}

export const ImageBuildsContext = createContext<ImageBuilds | null>(null);

export interface ImageBuild {
  building: boolean;
  /** Why the image's last build failed; unset while it's built again. */
  failure?: ImageBuildFailure;
  /** Why the rebuild asked for here didn't start. */
  error: string | null;
  /** The rebuild asked for here succeeded. */
  rebuilt: boolean;
  /** Whether a rebuild can be asked for now. */
  canRebuild: boolean;
  rebuild: () => void;
  openProjectTrust: (dirPath: string) => void;
}

/** Follows one image's builds and rebuilds it. Null outside the app window's provider. */
export function useImageBuild(image: string): ImageBuild | null {
  const builds = useContext(ImageBuildsContext);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // The status when the rebuild was asked for: the build is only over once
  // a later one doesn't list it.
  const [askedAt, setAskedAt] = useState<ImageBuildStatusData | null | undefined>(undefined);
  if (!builds) return null;

  const { status, rebuild, openProjectTrust } = builds;
  const ref = normalizeImageRef(image);
  const building = starting || !!status?.images?.includes(ref);
  const failure = status?.failed?.find((f) => f.image === ref);
  return {
    building,
    failure,
    error,
    rebuilt: askedAt !== undefined && askedAt !== status && !building && !failure && !error,
    // A project image can't be built while the agent image under it is.
    canRebuild: !building && status?.state !== "building",
    rebuild: () => {
      setStarting(true);
      setError(null);
      setAskedAt(status);
      rebuild(image)
        .catch((e) => setError((e as Error).message.trim()))
        .finally(() => setStarting(false));
    },
    openProjectTrust,
  };
}
