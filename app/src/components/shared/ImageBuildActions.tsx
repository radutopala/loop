import type { ImageBuild } from "../../hooks/useImageBuild";
import { useTheme } from "../../ThemeContext";

/**
 * What to do about an image that failed to build: rebuild it, and when the
 * build was refused because the project's .loop/container isn't trusted, go
 * to where it is. onLeave is called when that leads away from the view.
 * builtText is what it says once the image is built.
 */
export function ImageBuildActions({ build, builtText = "Built", onLeave }: { build: ImageBuild; builtText?: string; onLeave?: () => void }) {
  const { colors } = useTheme();
  const { failure } = build;
  const buttonStyle: React.CSSProperties = {
    padding: "3px 10px",
    borderRadius: 6,
    border: `1px solid ${colors.border}`,
    background: "transparent",
    color: colors.text,
    fontSize: 12,
    fontFamily: "inherit",
    cursor: "pointer",
  };
  return (
    <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 8 }}>
      {failure?.untrusted && (
        <button
          type="button"
          data-testid="image-build-trust"
          onClick={() => {
            build.openProjectTrust(failure.dir_path);
            onLeave?.();
          }}
          style={buttonStyle}
        >
          Review in Settings → Project
        </button>
      )}
      <button
        type="button"
        data-testid="image-rebuild"
        onClick={build.rebuild}
        disabled={!build.canRebuild}
        style={{ ...buttonStyle, cursor: build.canRebuild ? "pointer" : "default", opacity: build.canRebuild ? 1 : 0.6 }}
      >
        {build.building ? "Rebuilding…" : "Rebuild"}
      </button>
      {build.rebuilt && (
        <span data-testid="image-rebuilt" style={{ color: colors.active, fontSize: 12 }}>
          {builtText}
        </span>
      )}
      {build.error && (
        <span data-testid="image-rebuild-error" style={{ color: colors.error, fontSize: 12 }}>
          {build.error}
        </span>
      )}
    </div>
  );
}
