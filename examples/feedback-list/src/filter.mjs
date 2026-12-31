import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const __dirname = dirname(fileURLToPath(import.meta.url));
const DEFAULT_DATA_PATH = join(__dirname, "..", "feedback.json");

export function loadFeedback(dataPath = DEFAULT_DATA_PATH) {
  return JSON.parse(readFileSync(dataPath, "utf8"));
}

export function filterFeedback(items, filters = {}) {
  const status = (filters.status ?? "").trim();
  const category = (filters.category ?? "").trim();
  const query = (filters.q ?? filters.query ?? "").trim().toLowerCase();

  return items.filter((item) => {
    if (status && status !== "all" && item.status !== status) {
      return false;
    }
    if (category && category !== "all" && item.category !== category) {
      return false;
    }
    if (query) {
      const haystack = [
        item.id,
        item.title,
        item.customer,
        item.plan,
        item.category,
        item.status,
        item.notes,
      ]
        .join(" ")
        .toLowerCase();
      if (!haystack.includes(query)) {
        return false;
      }
    }
    return true;
  });
}

export function getFacets(items) {
  const unique = (key) => [...new Set(items.map((item) => item[key]))];
  return {
    statuses: unique("status"),
    categories: unique("category"),
  };
}
