import { describe, expect, it } from "vitest";
import { isContainerKey, makeContainerKey, parseContainerKey } from "./containerFileKey";

describe("containerFileKey", () => {
  it("round-trips a container and a path with colons in it", () => {
    const key = makeContainerKey("abc123", "/tmp/a:b.txt");
    expect(key).toBe("ctr:abc123:/tmp/a:b.txt");
    expect(parseContainerKey(key)).toEqual({ containerId: "abc123", path: "/tmp/a:b.txt" });
    expect(isContainerKey(key)).toBe(true);
  });

  it.each([
    ["a root file's key", "0:src/a.ts"],
    ["a key with no container id", "ctr::/tmp/a"],
    ["a key with no path separator", "ctr:abc"],
  ])("gives null for %s", (_name, key) => {
    expect(parseContainerKey(key)).toBeNull();
    expect(isContainerKey(key)).toBe(false);
  });
});
