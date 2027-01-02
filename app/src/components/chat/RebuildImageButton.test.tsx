import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { type ImageBuilds, ImageBuildsContext } from "../../hooks/useImageBuild";
import type { ImageBuildStatusData } from "../../types";
import { RebuildImageButton } from "./RebuildImageButton";

const MESSAGE = "⚠️ The run failed:\n```\nimage proj:latest is out of date: it was built by loop 1\n```";
const failure = { image: "proj:latest", reason: "E: x", dir_path: "/p", failed_at: "2027-01-02T10:00:00Z" };

function setup(status: ImageBuildStatusData | null, over: Partial<ImageBuilds> = {}, content = MESSAGE) {
  const builds: ImageBuilds = { status, rebuild: vi.fn(async () => {}), openProjectTrust: vi.fn(), ...over };
  const ui = (s: ImageBuildStatusData | null) => (
    <ImageBuildsContext.Provider value={{ ...builds, status: s }}>
      <RebuildImageButton content={content} />
    </ImageBuildsContext.Provider>
  );
  const { rerender } = render(ui(status));
  return { builds, update: (s: ImageBuildStatusData) => rerender(ui(s)) };
}

const button = () => screen.getByTestId("image-rebuild") as HTMLButtonElement;

describe("RebuildImageButton", () => {
  it("renders nothing for other messages, or outside the app's provider", () => {
    setup(null, {}, "hello");
    render(<RebuildImageButton content={MESSAGE} />);
    expect(screen.queryByTestId("chat-image-rebuild")).toBeNull();
  });

  it("rebuilds the image and says when it's built", async () => {
    const { builds, update } = setup({ state: "completed", failed: [failure] });
    expect(button().textContent).toBe("Rebuild");
    await userEvent.click(button());
    expect(builds.rebuild).toHaveBeenCalledWith("proj:latest");
    expect(screen.queryByTestId("image-rebuilt")).toBeNull();
    update({ state: "completed", images: ["proj:latest"] });
    expect(button().disabled).toBe(true);
    expect(button().textContent).toBe("Rebuilding…");
    update({ state: "completed" });
    expect(screen.getByTestId("image-rebuilt").textContent).toBe("Built. Send your message again.");
  });

  it("doesn't call a rebuild that failed again built", async () => {
    const { update } = setup({ state: "completed", failed: [failure] });
    await userEvent.click(button());
    update({ state: "completed", images: ["proj:latest"] });
    update({ state: "completed", failed: [failure] });
    expect(screen.queryByTestId("image-rebuilt")).toBeNull();
    expect(button().disabled).toBe(false);
  });

  it("is busy until the rebuild started, and shows why it didn't", async () => {
    let refuse!: (e: Error) => void;
    setup(null, { rebuild: () => new Promise((_, reject) => (refuse = reject)) });
    await userEvent.click(button());
    expect(button().textContent).toBe("Rebuilding…");
    await act(async () => refuse(new Error("build already in progress\n")));
    expect(button().disabled).toBe(false);
    expect(screen.getByTestId("image-rebuild-error").textContent).toBe("build already in progress");
  });

  it("waits for the agent image's own build", () => {
    setup({ state: "building" });
    expect(button().disabled).toBe(true);
    expect(button().textContent).toBe("Rebuild");
  });

  it("leads to Settings when the container files aren't trusted", async () => {
    const { builds } = setup({ state: "completed", failed: [{ ...failure, untrusted: true }] });
    await userEvent.click(screen.getByTestId("image-build-trust"));
    expect(builds.openProjectTrust).toHaveBeenCalledWith("/p");
  });
});
