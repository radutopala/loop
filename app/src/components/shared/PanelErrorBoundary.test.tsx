import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PanelErrorBoundary } from "./PanelErrorBoundary";

const state = { fail: true };

function Flaky() {
  if (state.fail) throw new Error("Cannot read properties of undefined (reading 'toLowerCase')");
  return <div>panel body</div>;
}

describe("PanelErrorBoundary", () => {
  beforeEach(() => {
    state.fail = true;
    // React reports the caught error on the console; keep the output quiet.
    vi.spyOn(console, "error").mockImplementation(() => {});
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders its children when nothing throws", () => {
    state.fail = false;
    render(
      <PanelErrorBoundary label="Database">
        <Flaky />
      </PanelErrorBoundary>,
    );
    expect(screen.getByText("panel body")).toBeTruthy();
  });

  it("shows the error in the pane and keeps its siblings", () => {
    render(
      <>
        <div>other pane</div>
        <PanelErrorBoundary label="Database">
          <Flaky />
        </PanelErrorBoundary>
      </>,
    );
    expect(screen.getByRole("alert").textContent).toContain("The Database pane ran into an error.");
    expect(screen.getByText("Cannot read properties of undefined (reading 'toLowerCase')")).toBeTruthy();
    expect(screen.getByText("other pane")).toBeTruthy();
  });

  it("renders again on Try again", () => {
    render(
      <PanelErrorBoundary label="Database">
        <Flaky />
      </PanelErrorBoundary>,
    );
    state.fail = false;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(screen.getByText("panel body")).toBeTruthy();
  });

  it("clears the error when the reset key changes, and only then", () => {
    const { rerender } = render(
      <PanelErrorBoundary label="Database" resetKey="a">
        <Flaky />
      </PanelErrorBoundary>,
    );
    state.fail = false;
    rerender(
      <PanelErrorBoundary label="Database" resetKey="a">
        <Flaky />
      </PanelErrorBoundary>,
    );
    expect(screen.getByRole("alert")).toBeTruthy();
    rerender(
      <PanelErrorBoundary label="Database" resetKey="b">
        <Flaky />
      </PanelErrorBoundary>,
    );
    expect(screen.getByText("panel body")).toBeTruthy();
  });
});
