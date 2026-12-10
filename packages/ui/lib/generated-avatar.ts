import { createAvatar } from "@dicebear/core";
import * as shapes from "@dicebear/shapes";

/**
 * Mid-tone hues that stay distinct from each other and readable on both the
 * light and the dark theme. The style draws three shapes in three different
 * colors and fills the background with one of the remaining ones, so every
 * avatar mixes four of these.
 */
const GENERATED_AVATAR_COLORS = [
  "3b6fd8",
  "14a38b",
  "e3a21a",
  "e5554f",
  "8b5cf6",
  "d9468f",
  "5ba33b",
  "0e9fc4",
];

// A board renders the same few agents many times; reuse their SVGs.
const CACHE_LIMIT = 256;
const cache = new Map<string, string>();

/**
 * Builds a deterministic avatar for an agent or squad that has no image or
 * emoji. The same seed always yields the same picture, and everything runs
 * locally: the result is a `data:` URI, so no image is fetched from anywhere.
 */
export function generatedAvatarDataUri(seed: string): string {
  const cached = cache.get(seed);
  if (cached) return cached;

  const uri = createAvatar(shapes, {
    seed,
    backgroundColor: GENERATED_AVATAR_COLORS,
    shape1Color: GENERATED_AVATAR_COLORS,
    shape2Color: GENERATED_AVATAR_COLORS,
    shape3Color: GENERATED_AVATAR_COLORS,
  }).toDataUri();

  if (cache.size >= CACHE_LIMIT) cache.clear();
  cache.set(seed, uri);
  return uri;
}
