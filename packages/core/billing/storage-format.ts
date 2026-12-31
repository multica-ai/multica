const STORAGE_UNITS = ["B", "KB", "MB", "GB", "TB"] as const;

/**
 * Storage in decimal units, as plans are sold: 1 GB is 10^9 bytes. Whole
 * numbers drop the decimal ("1 GB"); others keep one ("23.4 GB").
 */
export function formatStorageBytes(bytes: number, locale?: string, precision = 1): string {
  let value = Math.max(0, bytes);
  let unit = 0;
  while (value >= 1000 && unit < STORAGE_UNITS.length - 1) {
    value /= 1000;
    unit++;
  }
  const scale = 10 ** precision;
  let rounded = Math.round(value * scale) / scale;
  // 999.99 MB rounds to 1000 MB; show it as 1 GB instead.
  if (rounded >= 1000 && unit < STORAGE_UNITS.length - 1) {
    rounded /= 1000;
    unit++;
  }
  const formatted = new Intl.NumberFormat(locale, {
    maximumFractionDigits: precision,
  }).format(rounded);
  return `${formatted} ${STORAGE_UNITS[unit]}`;
}
