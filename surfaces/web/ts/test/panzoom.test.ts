import { describe, expect, it } from "vitest";
import { fit, zoomAt } from "../src/view/panzoom.js";

describe("panzoom", () => {
  it("fits a picture in the middle of the box", () => {
    expect(fit(200, 100, 100, 100)).toEqual({ scale: 0.5, x: 0, y: 25 });
    expect(fit(10, 10, 100, 100)).toEqual({ scale: 2, x: 40, y: 40 });
  });

  it("keeps the point under the pointer in place, and stops at its limits", () => {
    const s = zoomAt({ scale: 1, x: 10, y: 0 }, 2, 60, 50);
    expect(s).toEqual({ scale: 2, x: -40, y: -50 });
    expect((60 - s.x) / s.scale).toBe(50);
    expect(zoomAt(s, 1000, 0, 0).scale).toBe(10);
    expect(zoomAt(s, 0.0001, 0, 0).scale).toBe(0.1);
  });
});
