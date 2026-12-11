import type { SVGProps } from "react";

// 16x16 pixel-by-pixel geometric voxel bucket mark:
// '#' = primary pixel (currentColor), '+' = tonal pixel (currentColor @ 32%), '.' = transparent
const PIXEL_GRID = [
  "......####......",
  "....########....",
  "..###++++++###..",
  ".##+++####+++##.",
  ".#++##....##++#.",
  ".##...####...##.",
  ".#.##......##.#.",
  ".#...######...#.",
  ".#.#...##...+.#.",
  ".#.##..##..++.#.",
  ".#.....##.....#.",
  ".#.###.##..++.#.",
  ".##....##....##.",
  "..###..##..###..",
  "....########....",
  "......####......",
] as const;

type Pixel = { x: number; y: number; tone: "primary" | "muted" };

const PIXELS: Pixel[] = [];
PIXEL_GRID.forEach((row, y) => {
  for (let x = 0; x < row.length; x += 1) {
    const ch = row[x];
    if (ch === "#") PIXELS.push({ x, y, tone: "primary" });
    else if (ch === "+") PIXELS.push({ x, y, tone: "muted" });
  }
});

export interface PixelLogoProps extends Omit<SVGProps<SVGSVGElement>, "width" | "height"> {
  size?: number;
}

export function PixelLogo({ size = 24, className, ...rest }: PixelLogoProps) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 16 16"
      width={size}
      height={size}
      shapeRendering="crispEdges"
      aria-hidden="true"
      className={className ? `pixel-logo ${className}` : "pixel-logo"}
      {...rest}
    >
      {PIXELS.map(({ x, y, tone }) => (
        <rect
          key={`${x}-${y}`}
          x={x}
          y={y}
          width={1}
          height={1}
          fill="currentColor"
          fillOpacity={tone === "muted" ? 0.34 : 1}
        />
      ))}
    </svg>
  );
}
