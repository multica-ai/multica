import { type ClassValue, clsx } from "clsx";
import { extendTailwindMerge } from "tailwind-merge";

// The role-named font sizes in tailwind.config.js are not in tailwind-merge's
// default scale, so it reads `text-body-sm` as a text color and drops the real
// color class beside it — leaving the text with no color at all (black, which
// is invisible on the dark theme). Register the scale so font size and color
// merge independently. Keep this list in sync with `theme.extend.fontSize`.
const twMerge = extendTailwindMerge({
  extend: {
    classGroups: {
      "font-size": [
        {
          text: [
            "micro",
            "caption",
            "footnote",
            "body-sm",
            "body",
            "body-lg",
            "subtitle",
            "title",
            "headline",
            "display",
            "display-lg",
          ],
        },
      ],
    },
  },
});

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}
