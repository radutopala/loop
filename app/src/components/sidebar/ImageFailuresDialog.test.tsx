import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { getImageBuildLog } from "../../api/image";
import { ImageBuildsContext } from "../../hooks/useImageBuild";
import type { ImageBuildFailure, ImageBuildStatusData } from "../../types";
import { ImageFailuresDialog } from "./ImageFailuresDialog";

vi.mock("../../api/image", () => ({ getImageBuildLog: vi.fn() }));

const failure = (over: Partial<ImageBuildFailure> = {}): ImageBuildFailure => ({
  image: "a:latest",
  reason: "E: no patch",
  dir_path: "/a",
  failed_at: "2027-01-02T10:00:00Z",
  ...over,
});

function setup(failed: ImageBuildFailure[]) {
  const onClose = vi.fn();
  const openProjectTrust = vi.fn();
  const ui = (status: ImageBuildStatusData) => (
    <ImageBuildsContext.Provider value={{ status, rebuild: vi.fn(async () => {}), openProjectTrust }}>
      <ImageFailuresDialog failed={status.failed ?? []} onClose={onClose} />
    </ImageBuildsContext.Provider>
  );
  const { rerender } = render(ui({ state: "completed", failed }));
  return { onClose, openProjectTrust, update: (s: ImageBuildStatusData) => rerender(ui(s)) };
}

beforeEach(() => {
  vi.mocked(getImageBuildLog).mockReset();
});

describe("ImageFailuresDialog", () => {
  it("lists each image with its reason", () => {
    setup([failure(), failure({ image: "b:latest", reason: "E: other" })]);
    expect(screen.getAllByTestId("failed-image")).toHaveLength(2);
    expect(screen.getAllByTestId("failed-image-reason").map((e) => e.textContent)).toEqual(["E: no patch", "E: other"]);
  });

  it("keeps an image listed while it's rebuilt and after", () => {
    const { update } = setup([failure()]);
    update({ state: "completed", images: ["a:latest"] });
    expect(screen.getByTestId("failed-image").textContent).toContain("a:latest");
    expect(screen.queryByTestId("failed-image-reason")).toBeNull();
    expect(screen.getByTestId("image-rebuild").textContent).toBe("Rebuilding…");
    update({ state: "completed" });
    expect(screen.getByTestId("image-rebuilt").textContent).toBe("Built");
  });

  it("fetches the full output once", async () => {
    vi.mocked(getImageBuildLog).mockResolvedValue("step 1\nstep 2");
    setup([failure()]);
    const toggle = screen.getByTestId("build-log-toggle");
    await userEvent.click(toggle);
    expect((await screen.findByText(/step 1/)).textContent).toBe("step 1\nstep 2");
    await userEvent.click(toggle);
    expect(screen.queryByTestId("build-log")).toBeNull();
    await userEvent.click(toggle);
    expect(screen.getByTestId("build-log").textContent).toBe("step 1\nstep 2");
    expect(getImageBuildLog).toHaveBeenCalledExactlyOnceWith("a:latest");
  });

  it("shows why the output can't be read", async () => {
    vi.mocked(getImageBuildLog).mockRejectedValue(new Error("no failed build\n"));
    setup([failure()]);
    fireEvent.click(screen.getByTestId("build-log-toggle"));
    expect(screen.getByTestId("build-log").textContent).toBe("Loading…");
    await screen.findByText("no failed build");
  });

  it("leads to Settings for an untrusted one, which has no output", async () => {
    const { onClose, openProjectTrust } = setup([failure({ untrusted: true })]);
    expect(screen.queryByTestId("build-log-toggle")).toBeNull();
    await userEvent.click(screen.getByTestId("image-build-trust"));
    expect(openProjectTrust).toHaveBeenCalledWith("/a");
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("closes on Esc, the close button and a click outside only", async () => {
    const { onClose } = setup([failure()]);
    fireEvent.keyDown(window, { key: "a" });
    await userEvent.click(screen.getByTestId("image-failures"));
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.keyDown(window, { key: "Escape" });
    await userEvent.click(screen.getByTestId("image-failures-close"));
    await userEvent.click(screen.getByTestId("image-failures-backdrop"));
    expect(onClose).toHaveBeenCalledTimes(3);
  });
});
