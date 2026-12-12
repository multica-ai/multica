import { useEffect, useState } from "react";
import { MulticaBleedMark } from "@multica/ui/components/common/multica-graphics";
import { Check, FileText } from "@multica/ui/icons";
import { starPath, STAR_GRAPHIC_STROKE } from "@multica/ui/lib/multica-brand";
import { cn } from "@multica/ui/lib/utils";

export function Handoff() {
  return (
    <div aria-hidden className="relative mx-auto flex h-20 w-64 items-center justify-between">
      <svg className="absolute inset-0 text-faint-foreground" viewBox="0 0 256 80" fill="none">
        <path
          d="M36 43 C72 5 62 78 99 40 M157 40 C194 -3 176 67 220 37"
          stroke="currentColor"
          strokeDasharray="2 4"
          strokeWidth="1.5"
          strokeLinecap="round"
        />
      </svg>
      <FileText className="size-8 -rotate-12" strokeWidth={1.45} />
      <MulticaBleedMark className="size-12 text-brand" />
      <Check className="size-8 -rotate-6" strokeWidth={2.5} />
    </div>
  );
}

export function Print() {
  return (
    <svg viewBox="0 0 380 500" aria-hidden className="max-h-[80%] w-full overflow-visible text-foreground">
      {Array.from({ length: 23 }, (_, i) => {
        const t = i / 22;
        return (
          <g
            key={i}
            transform={`translate(${-10 + t * 210} ${391 - t * 186 - Math.sin(Math.PI * t) * 42}) rotate(${-20 + 65 * t}) scale(${1.2 + t * 1.46}) translate(-50 -50)`}
          >
            <path
              d={starPath(STAR_GRAPHIC_STROKE)}
              stroke="currentColor"
              strokeWidth=".55"
              className={cn("fill-background", i === 22 && "fill-current")}
              opacity={0.12 + 0.88 * t}
            />
          </g>
        );
      })}
    </svg>
  );
}

// Each illustration is delivered as a late image, with space reserved before decode.
const drawing = [
  '<path d="M320 43 447 12 381 104 365 68Z"/><path opacity=".5" d="M320 43 365 68 447 12Z" fill="black"/><path d="M365 68 447 12 354 59 351 89 371 81Z" fill="black"/><path d="M351 89 363 69 371 81Z"/><path d="M65 78 C146 -23 302 27 235 80 S134 52 332 58" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-dasharray="3 6"/>',
  '<g transform="rotate(-9 300 60)"><rect x="230" y="4" width="140" height="110" rx="6"/><path d="M248 29l6 6 10-12m-16 36 6 6 10-12m-16 36 6 6 10-12M280 30h74m-74 30h60m-60 30h68" stroke="black" stroke-width="5" fill="none"/></g>',
  '<path d="M201 5h150v70h-81l-38 23V75h-31Z"/><path d="M285 49h123v50h-20v18l-28-18h-75Z" stroke="black" stroke-width="6"/><path d="M224 28h85m8 45h60" stroke="black" stroke-width="5"/>',
].map(
  (path) =>
    "data:image/svg+xml," +
    encodeURIComponent(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 600 120" width="1200" height="240"><mask id="ink"><g color="white" fill="white">' +
        path +
        '</g></mask><rect width="600" height="120" mask="url(#ink)" fill="black"/></svg>',
    ),
);

// A monochrome image mask takes the active theme’s ink, including dark mode.
export function Artwork({ index, delay }: { index: number; delay: number }) {
  const [loaded, setLoaded] = useState(false);
  useEffect(() => {
    const timer = window.setTimeout(() => setLoaded(true), delay);
    return () => window.clearTimeout(timer);
  }, [delay]);
  return (
    <div aria-hidden className="relative aspect-[5/1] overflow-hidden rounded-lg bg-brand/8 text-brand">
      {loaded && (
        <div className="absolute inset-0 motion-safe:animate-in motion-safe:fade-in motion-safe:duration-150">
          <svg className="absolute inset-0 w-full" viewBox="0 0 600 120" fill="currentColor">
            {[
              [54, 31, 6],
              [128, 93, 4],
              [193, 24, 3],
              [492, 68, 7],
              [534, 32, 3],
              [314, 93, 3],
            ].map(([x, y, r]) => (
              <path key={x} d={starPath(12, x, y, r)} />
            ))}
          </svg>
          <div
            className="absolute inset-0 bg-current [mask-size:100%_100%]"
            style={{ maskImage: `url("${drawing[index]}")`, maskMode: "alpha" }}
          />
        </div>
      )}
    </div>
  );
}
