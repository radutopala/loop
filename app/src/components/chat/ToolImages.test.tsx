import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchToolImage } from "../../api/toolImages";
import { ToolActivityIndicator } from "./bubbles";
import { ChannelContext } from "./chatShared";

vi.mock("../../api/toolImages", () => ({ fetchToolImage: vi.fn() }));

const fetchImage = vi.mocked(fetchToolImage);
const createObjectURL = vi.fn(() => "blob:shot");
const revokeObjectURL = vi.fn();
let observers: { fire: (isIntersecting: boolean) => void; disconnect: ReturnType<typeof vi.fn> }[] = [];

beforeEach(() => {
  observers = [];
  fetchImage.mockReset().mockResolvedValue(new Blob(["png"]));
  createObjectURL.mockClear();
  revokeObjectURL.mockClear();
  vi.stubGlobal("URL", Object.assign(URL, { createObjectURL, revokeObjectURL }));
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      disconnect = vi.fn();
      observe = vi.fn();
      constructor(cb: IntersectionObserverCallback) {
        observers.push({
          fire: (isIntersecting) => act(() => cb([{ isIntersecting } as IntersectionObserverEntry], this as unknown as IntersectionObserver)),
          disconnect: this.disconnect,
        });
      }
    },
  );
});

afterEach(() => {
  vi.unstubAllGlobals();
});

const SOURCE = "[Image: source: /tmp/shot.png]";

function renderResult(images: string[], text = SOURCE) {
  return render(
    <ChannelContext.Provider value="ch-1">
      <ToolActivityIndicator toolName="screenshot" result={{ text, is_error: false, truncated: false, images }} />
    </ChannelContext.Provider>,
  );
}

describe("ToolImages", () => {
  it("loads a thumbnail once it is near, in place of the file's path", async () => {
    const { unmount } = renderResult(["a.png"], `Page: Home\n${SOURCE}`);
    expect(screen.getByText("Page: Home")).toBeTruthy();
    expect(screen.queryByText(/Image: source/)).toBeNull();
    observers[0]!.fire(false);
    expect(fetchImage).not.toHaveBeenCalled();

    observers[0]!.fire(true);
    expect(fetchImage).toHaveBeenCalledExactlyOnceWith("ch-1", "a.png");
    expect((await screen.findByAltText("Tool result")).getAttribute("src")).toBe("blob:shot");

    unmount();
    expect(observers[0]!.disconnect).toHaveBeenCalled();
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith("blob:shot");
  });

  it("opens larger on a click, and closes on Esc or a click", async () => {
    renderResult(["a.png"]);
    observers[0]!.fire(true);
    await screen.findByAltText("Tool result");

    fireEvent.click(screen.getByTestId("tool-image"));
    expect(screen.getByAltText("Tool result, full size").getAttribute("src")).toBe("blob:shot");
    fireEvent.keyDown(window, { key: "a" });
    expect(screen.getByTestId("tool-image-viewer")).toBeTruthy();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByTestId("tool-image-viewer")).toBeNull();

    fireEvent.click(screen.getByTestId("tool-image"));
    fireEvent.click(screen.getByTestId("tool-image-viewer"));
    expect(screen.queryByTestId("tool-image-viewer")).toBeNull();
  });

  it("shows the path again when an image is gone", async () => {
    fetchImage.mockRejectedValueOnce(new Error("image not found"));
    renderResult(["old.png", "a.png"]);
    for (const o of observers) o.fire(true);
    await waitFor(() => expect(screen.getByText(SOURCE)).toBeTruthy());
    expect(screen.getAllByTestId("tool-image")).toHaveLength(1);
  });

  it.each(["resolves", "rejects"])("drops an image whose load %s after it left the screen", async (how) => {
    let settle = () => {};
    fetchImage.mockReturnValue(
      new Promise((resolve, reject) => {
        settle = () => (how === "resolves" ? resolve(new Blob()) : reject(new Error("gone")));
      }),
    );
    const { unmount } = renderResult(["a.png"]);
    observers[0]!.fire(true);
    unmount();
    await act(async () => settle());
    expect(createObjectURL).not.toHaveBeenCalled();
    expect(revokeObjectURL).not.toHaveBeenCalled();
  });
});
