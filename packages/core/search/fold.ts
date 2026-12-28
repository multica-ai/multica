// Dependency-free: this file runs inside the search index worker.

// Text without non-ASCII characters has nothing to fold.
const NON_ASCII = /[\u0080-\uffff]/;

/**
 * Removes diacritics and stroke letters đ, ø and ł, following the server's `foldText` / `unaccent`
 * (server/internal/handler/search_fold.go). Case is kept.
 */
export function foldText(text: string): string {
  if (!NON_ASCII.test(text)) return text;
  const folded = text
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .replace(/đ/g, "d")
    .replace(/Đ/g, "D")
    .replace(/ø/g, "o")
    .replace(/Ø/g, "O")
    .replace(/ł/g, "l")
    .replace(/Ł/g, "L")
    .normalize("NFC");
  // Keeps one copy of text that had nothing to fold.
  return folded === text ? text : folded;
}

/**
 * `foldText` plus, for every UTF-16 unit of the result, the range of `text` it
 * came from, so a match in the folded text can be marked in the original.
 */
export function foldWithOffsets(text: string): { folded: string; starts: number[]; ends: number[] } {
  let folded = "";
  const starts: number[] = [];
  const ends: number[] = [];
  let offset = 0;
  for (const char of text) {
    const next = offset + char.length;
    const part = foldText(char);
    // A combining mark folds to nothing and belongs to the letter before it.
    if (part === "" && ends.length > 0) ends[ends.length - 1] = next;
    for (let i = 0; i < part.length; i++) {
      starts.push(offset);
      ends.push(next);
    }
    folded += part;
    offset = next;
  }
  return { folded, starts, ends };
}
