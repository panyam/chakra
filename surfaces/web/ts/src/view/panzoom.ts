// PanZoom is where a picture is in the full-screen view, and how large.
export interface PanZoom {
  scale: number;
  x: number;
  y: number;
}

const MIN = 0.1;
const MAX = 10;

// fit puts a picture in the middle of a box, as large as the box allows, and
// at most twice its own size.
export function fit(width: number, height: number, boxWidth: number, boxHeight: number): PanZoom {
  const scale = Math.max(MIN, Math.min(boxWidth / width, boxHeight / height, 2));
  return { scale, x: (boxWidth - width * scale) / 2, y: (boxHeight - height * scale) / 2 };
}

// zoomAt scales by factor and keeps the point (cx, cy) of the box where it is.
export function zoomAt(s: PanZoom, factor: number, cx: number, cy: number): PanZoom {
  const scale = Math.min(MAX, Math.max(MIN, s.scale * factor));
  const k = scale / s.scale;
  return { scale, x: cx - (cx - s.x) * k, y: cy - (cy - s.y) * k };
}
