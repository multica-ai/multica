import * as chrono from "chrono-node";
import { toDateOnly } from "../issues/date";

export const DEFAULT_NATURAL_MORNING_HOUR = 9;
const MINUTE_MS = 60_000;
const HOUR_MS = 60 * MINUTE_MS;
const DAY_MS = 24 * HOUR_MS;
const MAX_DATE_MS = 8.64e15;
const LATE_NIGHT_START_HOUR = 22;
const LATE_NIGHT_END_HOUR = 6;

export type NaturalTimeError = "past" | "too_far" | "unrecognized";

export type NaturalCandidateDisambiguation =
  | "tomorrow_monday"
  | "following_monday";

export interface NaturalDateTimeCandidate {
  date: Date;
  disambiguation?: NaturalCandidateDisambiguation;
}

export interface NaturalDateTimeResult {
  candidates: NaturalDateTimeCandidate[];
  error?: NaturalTimeError;
}

export interface NaturalDateTimeOptions {
  locale?: string;
  /** Maximum elapsed days allowed from `now` (e.g. 366 for Inbox snooze). */
  maxDays?: number;
}

export interface NaturalDateOnlyCandidate {
  /** Local calendar day in "YYYY-MM-DD" format. */
  dateOnly: string;
  /** Local midnight Date corresponding to `dateOnly`. */
  date: Date;
  disambiguation?: NaturalCandidateDisambiguation;
}

export interface NaturalDateOnlyResult {
  candidates: NaturalDateOnlyCandidate[];
  error?: NaturalTimeError;
}

export interface NaturalDateOnlyOptions {
  locale?: string;
  /** Minimum / maximum allowed calendar years (defaults to now.year - 5 .. +5). */
  minYear?: number;
  maxYear?: number;
}

const WEEKDAY_MAP: Record<string, number> = {
  sun: 0,
  sunday: 0,
  周日: 0,
  周天: 0,
  星期日: 0,
  星期天: 0,
  礼拜日: 0,
  礼拜天: 0,
  禮拜日: 0,
  禮拜天: 0,
  週日: 0,
  週天: 0,
  mon: 1,
  monday: 1,
  周一: 1,
  星期一: 1,
  礼拜一: 1,
  禮拜一: 1,
  週一: 1,
  tue: 2,
  tues: 2,
  tuesday: 2,
  周二: 2,
  星期二: 2,
  礼拜二: 2,
  禮拜二: 2,
  週二: 2,
  wed: 3,
  weds: 3,
  wednesday: 3,
  周三: 3,
  星期三: 3,
  礼拜三: 3,
  禮拜三: 3,
  週三: 3,
  thu: 4,
  thur: 4,
  thurs: 4,
  thursday: 4,
  周四: 4,
  星期四: 4,
  礼拜四: 4,
  禮拜四: 4,
  週四: 4,
  fri: 5,
  friday: 5,
  周五: 5,
  星期五: 5,
  礼拜五: 5,
  禮拜五: 5,
  週五: 5,
  sat: 6,
  saturday: 6,
  周六: 6,
  星期六: 6,
  礼拜六: 6,
  禮拜六: 6,
  週六: 6,
};

const MONTH_MAP: Record<string, number> = {
  jan: 0,
  january: 0,
  feb: 1,
  february: 1,
  mar: 2,
  march: 2,
  apr: 3,
  april: 3,
  may: 4,
  jun: 5,
  june: 5,
  jul: 6,
  july: 6,
  aug: 7,
  august: 7,
  sep: 8,
  sept: 8,
  september: 8,
  oct: 9,
  october: 9,
  nov: 10,
  november: 10,
  dec: 11,
  december: 11,
};

const ZH_NUM: Record<string, number> = {
  一: 1,
  两: 2,
  兩: 2,
  二: 2,
  三: 3,
  四: 4,
  五: 5,
  六: 6,
  七: 7,
  八: 8,
  九: 9,
  十: 10,
};

const NATURAL_PREFIX_WORDS = [
  "today",
  "tonight",
  "tomorrow",
  "tmrw",
  "monday",
  "tuesday",
  "wednesday",
  "thursday",
  "friday",
  "saturday",
  "sunday",
  "morning",
  "noon",
  "midday",
  "afternoon",
  "evening",
  "night",
  "midnight",
  "weekend",
  "next week",
  "next month",
  "next monday",
  "next tuesday",
  "next wednesday",
  "next thursday",
  "next friday",
  "next saturday",
  "next sunday",
  "this monday",
  "this tuesday",
  "this wednesday",
  "this thursday",
  "this friday",
  "this saturday",
  "this sunday",
  "this weekend",
  "end of day",
  "end of week",
  "end of month",
  "eod",
  "eow",
  "eom",
  "half an hour",
  "day after tomorrow",
  "january",
  "february",
  "march",
  "april",
  "may",
  "june",
  "july",
  "august",
  "september",
  "october",
  "november",
  "december",
  "今天",
  "今早",
  "今晚",
  "明天",
  "明早",
  "后天",
  "後天",
  "大后天",
  "大後天",
  "下周一",
  "下周二",
  "下周三",
  "下周四",
  "下周五",
  "下周六",
  "下周日",
  "下週一",
  "下週二",
  "下週三",
  "下週四",
  "下週五",
  "下週六",
  "下週日",
  "下星期",
  "下个月",
  "下個月",
  "下月初",
  "本周",
  "本週",
  "这周",
  "這周",
  "星期",
  "礼拜",
  "禮拜",
  "周末",
  "週末",
  "本周末",
  "本週末",
  "月底",
  "半小时后",
  "半個小時後",
  "上午",
  "中午",
  "下午",
  "傍晚",
  "晚上",
  "午夜",
  // Common non-EN chrono locale starts
  "demain",
  "lundi",
  "mardi",
  "mercredi",
  "jeudi",
  "vendredi",
  "samedi",
  "dimanche",
  "mañana",
  "lunes",
  "martes",
  "miércoles",
  "jueves",
  "viernes",
  "sábado",
  "domingo",
  "amanhã",
  "segunda",
  "terça",
  "quarta",
  "quinta",
  "sexta",
  "明日",
  "来週",
  "завтра",
];

/**
 * True when `input` looks like an in-progress natural time expression the user
 * has not finished typing yet (e.g. `"mond"`, `"tomo"`, `"next "`, `"in 2 "`,
 * `"下周三下"`, `"12月"`). Used to avoid flashing errors mid-word.
 */
export function isNaturalTimePrefix(input: string): boolean {
  const normalized = input.trim().toLowerCase().normalize("NFKC").replace(/\s+/g, " ");
  if (!normalized) return false;
  if (NATURAL_PREFIX_WORDS.some((word) => word.startsWith(normalized) && word !== normalized)) {
    return true;
  }
  // Partial connectors/qualifiers in progress: "in", "in 2", "next", "this", "fri at", "2027-", "12月"
  if (/^(?:in|next|this|at)$/.test(normalized)) return true;
  if (/^(?:in\s+)?\d+(?:\.\d+)?$/.test(normalized)) return true;
  if (/^(?:next|this)\s+[a-z]{1,8}$/.test(normalized)) {
    const tail = normalized.split(" ")[1]!;
    return NATURAL_PREFIX_WORDS.some((w) => w.startsWith(tail));
  }
  if (/^(?:in\s+)?\d+(?:\.\d+)?\s*(?:min|hour|day|week|mon|year|分|小|个|個)$/.test(normalized)) {
    return true;
  }
  if (/^\d{4}-(?:\d{1,2}-?)?$/.test(normalized)) return true;
  if (/^\d{4}年(?:\d{1,2}月?)?$/.test(normalized)) return true;
  if (/^\d{1,2}[/月]$/.test(normalized)) return true;
  if (/^(?:周|週|星期|礼拜|禮拜)$/.test(normalized)) return true;
  if (/\s+at$/.test(normalized)) return true;
  return false;
}

function parseAmount(raw: string): number | null {
  if (/^\d+(?:\.\d+)?$/.test(raw)) return Number(raw);
  return raw in ZH_NUM ? ZH_NUM[raw]! : null;
}

function startOfLocalDay(date: Date): Date {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate());
}

/** Construct a local wall-clock Date and reject DST skipped hours or day overflow. */
function buildLocalWallDate(
  year: number,
  monthIndex: number,
  day: number,
  hour: number,
  minute: number,
): Date | null {
  if (hour < 0 || hour > 23 || minute < 0 || minute > 59) return null;
  const date = new Date(year, monthIndex, day, hour, minute, 0, 0);
  if (
    !Number.isFinite(date.getTime()) ||
    date.getFullYear() !== year ||
    date.getMonth() !== monthIndex ||
    date.getDate() !== day ||
    date.getHours() !== hour ||
    date.getMinutes() !== minute
  ) {
    return null;
  }
  return date;
}

/** Construct a local wall-clock Date allowing day offsets (e.g. day + 7), rejecting DST skipped hours. */
function buildOffsetLocalDate(
  now: Date,
  dayOffset: number,
  hour: number,
  minute: number,
): Date | null {
  if (hour < 0 || hour > 23 || minute < 0 || minute > 59) return null;
  const date = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate() + dayOffset,
    hour,
    minute,
    0,
    0,
  );
  if (
    !Number.isFinite(date.getTime()) ||
    date.getHours() !== hour ||
    date.getMinutes() !== minute
  ) {
    return null;
  }
  return date;
}

function parseTimeTail(
  raw: string,
  options: { implicitEvening?: boolean } = {},
): { hour: number; minute: number } | null {
  const s = raw.trim().replace(/^at\s+/, "");
  if (!s) return null;
  const { implicitEvening = false } = options;

  if (/^(?:in the )?morning$|^(?:上午|早上|早)$/.test(s)) {
    return { hour: DEFAULT_NATURAL_MORNING_HOUR, minute: 0 };
  }
  if (/^(?:noon|midday|中午)$/.test(s)) return { hour: 12, minute: 0 };
  if (/^(?:in the )?afternoon$|^下午$/.test(s)) return { hour: 14, minute: 0 };
  if (/^(?:in the )?evening$|^(?:tonight|eod|end of day|傍晚|今晚)$/.test(s)) {
    return { hour: 18, minute: 0 };
  }
  if (/^(?:night|晚上)$/.test(s)) return { hour: 20, minute: 0 };
  if (/^(?:midnight|午夜)$/.test(s)) return { hour: 0, minute: 0 };

  const enClock = /^(\d{1,2})(?::(\d{2}))?\s*(am|pm)?$/.exec(s);
  if (enClock && (enClock[2] || enClock[3] || implicitEvening)) {
    let hour = Number(enClock[1]);
    const minute = Number(enClock[2] ?? "0");
    if (minute > 59) return null;
    if (enClock[3]) {
      if (hour < 1 || hour > 12) return null;
      hour = (hour % 12) + (enClock[3] === "pm" ? 12 : 0);
    } else if (implicitEvening && hour >= 1 && hour <= 11) {
      hour += 12;
    }
    if (hour > 23) return null;
    return { hour, minute };
  }

  const zhClock =
    /^(早上|上午|中午|下午|傍晚|晚上)?\s*(\d{1,2})\s*(?:点|點)(半|(\d{1,2})\s*(?:分)?)?$/.exec(
      s,
    );
  if (zhClock) {
    const period = zhClock[1];
    let hour = Number(zhClock[2]);
    const minute = zhClock[3] === "半" ? 30 : zhClock[4] ? Number(zhClock[4]) : 0;
    if (minute > 59 || hour > 23) return null;
    if (
      (period === "下午" || period === "傍晚" || period === "晚上" || (!period && implicitEvening)) &&
      hour >= 1 &&
      hour <= 11
    ) {
      hour += 12;
    } else if (period === "中午" && hour >= 1 && hour <= 5) {
      hour += 12;
    }
    return { hour, minute };
  }

  return null;
}

function getChronoParsers(locale?: string): Array<{ parse: typeof chrono.en.parse }> {
  const normalized = (locale ?? "en").toLowerCase();
  const parsers: Array<{ parse: typeof chrono.en.parse }> = [];
  if (normalized.startsWith("zh-hant") || normalized === "zh-tw" || normalized === "zh-hk") {
    parsers.push(chrono.zh.hant, chrono.zh.hans, chrono.en);
  } else if (normalized.startsWith("zh")) {
    parsers.push(chrono.zh.hans, chrono.zh.hant, chrono.en);
  } else if (normalized.startsWith("ja")) {
    parsers.push(chrono.ja, chrono.en);
  } else if (normalized.startsWith("fr")) {
    parsers.push(chrono.fr, chrono.en);
  } else if (normalized.startsWith("es")) {
    parsers.push(chrono.es, chrono.en);
  } else if (normalized.startsWith("pt")) {
    parsers.push(chrono.pt, chrono.en);
  } else if (normalized.startsWith("ru")) {
    parsers.push(chrono.ru, chrono.en);
  } else {
    parsers.push(chrono.en);
  }
  return parsers;
}

/** Inputs that look like malformed bare numbers or invalid clock expressions. */
function isMalformedNumericOrClock(text: string): boolean {
  if (/^[+-]?\d+(?:\.\d+)?$/.test(text)) return true;
  if (/^\d{1,2}:\d{1,2}(?:\s*(?:am|pm))?$/.test(text)) {
    return parseTimeTail(text) === null;
  }
  if (/^\d{1,2}\s*(?:am|pm)$/.test(text)) {
    return parseTimeTail(text) === null;
  }
  return false;
}

interface RawParsedCandidates {
  candidates: NaturalDateTimeCandidate[];
  error?: NaturalTimeError;
}

function parseCoreRules(
  text: string,
  now: Date,
  mode: "future_datetime" | "date_only",
): RawParsedCandidates | null {
  const defaultHour = mode === "date_only" ? 0 : DEFAULT_NATURAL_MORNING_HOUR;
  const todayStart = startOfLocalDay(now);

  // "this evening" means today's evening, like "today evening". Left to chrono it
  // came back as a 9:00 AM default (or "past"), and "this morning" rolled to tomorrow.
  text = text.replace(/^this (morning|afternoon|evening|night)$/, "today $1");

  // 1. Half an hour
  if (
    /^(?:in\s+)?(?:half an hour|half hour|半小时后?|半個?小時後?)$/.test(text)
  ) {
    if (mode === "date_only") return { candidates: [], error: "unrecognized" };
    return { candidates: [{ date: new Date(now.getTime() + 30 * MINUTE_MS) }] };
  }

  // 2. Explicit past durations (e.g. "2 days ago", "2天前")
  const ago =
    /^(\d+(?:\.\d+)?|[一两兩二三四五六七八九十])\s*(?:个|個)?(m|min(?:ute)?s?|h|hrs?|hours?|d|days?|w|weeks?|mo|months?|y|years?|分钟|分鐘|小时|小時|天|周|週|月|年)\s*(?:ago|前)$/.exec(
      text,
    );
  if (ago) {
    if (mode === "future_datetime") {
      return { candidates: [], error: "past" };
    }
    const amount = parseAmount(ago[1]!);
    const unit = ago[2]!;
    if (amount === null || amount <= 0) return { candidates: [], error: "unrecognized" };
    if (amount > 100_000) return { candidates: [], error: "too_far" };
    if (/^(?:d|days?|天)$/.test(unit)) {
      const date = buildOffsetLocalDate(now, -Math.round(amount), 0, 0);
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
    if (/^(?:w|weeks?|周|週)$/.test(unit)) {
      const date = buildOffsetLocalDate(now, -Math.round(amount * 7), 0, 0);
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
    return { candidates: [], error: "unrecognized" };
  }

  // 3. Forward durations (with optional clock time tail for day+ units)
  const duration =
    /^(?:in\s+)?([+-]?\d+(?:\.\d+)?|[一两兩二三四五六七八九十])\s*(个|個)?\s*(m|min(?:ute)?s?|h|hrs?|hours?|d|days?|w|weeks?|mo|months?|y|years?|分钟|分鐘|小时|小時|天|周|週|月|年)(后|後)?(?:\s+(.+))?$/.exec(
      text,
    );
  if (duration) {
    const rawNum = duration[1]!;
    if (rawNum.startsWith("-")) {
      return { candidates: [], error: mode === "future_datetime" ? "past" : "unrecognized" };
    }
    const classifier = duration[2] ?? "";
    const unit = duration[3]!;
    const suffix = duration[4] ?? "";
    const tailStr = duration[5]?.trim() ?? "";

    // Bare "12月" or "2027年" are incomplete Chinese calendar dates (not "+12 months" / "+2027 years").
    // Require classifier ("个/個") or suffix ("后/後") for Chinese month durations,
    // and require suffix ("后/後") for 4-digit or bare year-prefix inputs like "2027年".
    if (unit === "月" && !classifier && !suffix) {
      return { candidates: [], error: "unrecognized" };
    }
    if (unit === "年" && !suffix && /^\d{4}$/.test(rawNum)) {
      return { candidates: [], error: "unrecognized" };
    }

    const amount = parseAmount(rawNum);
    const tail = tailStr ? parseTimeTail(tailStr) : null;
    if (tailStr && !tail) return { candidates: [], error: "unrecognized" };
    if (amount === null || amount <= 0) {
      return { candidates: [], error: mode === "future_datetime" ? "past" : "unrecognized" };
    }

    if (/^(?:m|min(?:ute)?s?|分钟|分鐘)$/.test(unit)) {
      if (mode === "date_only" || tail) return { candidates: [], error: "unrecognized" };
      const targetMs = now.getTime() + Math.round(amount * MINUTE_MS);
      if (!Number.isFinite(targetMs) || Math.abs(targetMs) > MAX_DATE_MS) {
        return { candidates: [], error: "too_far" };
      }
      return { candidates: [{ date: new Date(targetMs) }] };
    }
    if (/^(?:h|hrs?|hours?|小时|小時)$/.test(unit)) {
      if (mode === "date_only" || tail) return { candidates: [], error: "unrecognized" };
      const targetMs = now.getTime() + Math.round(amount * HOUR_MS);
      if (!Number.isFinite(targetMs) || Math.abs(targetMs) > MAX_DATE_MS) {
        return { candidates: [], error: "too_far" };
      }
      return { candidates: [{ date: new Date(targetMs) }] };
    }

    const whole = Math.round(amount);
    if (whole !== amount) return { candidates: [], error: "unrecognized" };
    if (whole > 100_000) return { candidates: [], error: "too_far" };

    // Resolve target local calendar day via noon anchor to avoid DST shifts on intermediate dates.
    let targetYear = now.getFullYear();
    let targetMonth = now.getMonth();
    let targetDay = now.getDate();
    if (/^(?:d|days?|天)$/.test(unit)) {
      const anchor = new Date(targetYear, targetMonth, targetDay + whole, 12, 0, 0, 0);
      targetYear = anchor.getFullYear();
      targetMonth = anchor.getMonth();
      targetDay = anchor.getDate();
    } else if (/^(?:w|weeks?|周|週)$/.test(unit)) {
      const anchor = new Date(targetYear, targetMonth, targetDay + whole * 7, 12, 0, 0, 0);
      targetYear = anchor.getFullYear();
      targetMonth = anchor.getMonth();
      targetDay = anchor.getDate();
    } else if (/^(?:mo|months?|月)$/.test(unit)) {
      const monthAnchor = new Date(targetYear, targetMonth + whole, 1, 12, 0, 0, 0);
      targetYear = monthAnchor.getFullYear();
      targetMonth = monthAnchor.getMonth();
      const last = new Date(targetYear, targetMonth + 1, 0).getDate();
      targetDay = Math.min(now.getDate(), last);
    } else if (/^(?:y|years?|年)$/.test(unit)) {
      targetYear = targetYear + whole;
      const last = new Date(targetYear, targetMonth + 1, 0).getDate();
      targetDay = Math.min(now.getDate(), last);
    } else {
      return { candidates: [], error: "unrecognized" };
    }
    if (!Number.isFinite(targetYear)) {
      return { candidates: [], error: "too_far" };
    }

    if (mode === "date_only") {
      const date = buildLocalWallDate(targetYear, targetMonth, targetDay, 0, 0);
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
    if (tail) {
      const wall = buildLocalWallDate(targetYear, targetMonth, targetDay, tail.hour, tail.minute);
      return wall ? { candidates: [{ date: wall }] } : { candidates: [], error: "unrecognized" };
    }
    // Late-night day+ snoozes (22:00–06:00) snap to 9:00 AM instead of waking in the middle of the night.
    const keepHour =
      now.getHours() >= LATE_NIGHT_START_HOUR || now.getHours() < LATE_NIGHT_END_HOUR
        ? DEFAULT_NATURAL_MORNING_HOUR
        : now.getHours();
    const keepMinute =
      now.getHours() >= LATE_NIGHT_START_HOUR || now.getHours() < LATE_NIGHT_END_HOUR
        ? 0
        : now.getMinutes();
    const wall = buildLocalWallDate(targetYear, targetMonth, targetDay, keepHour, keepMinute);
    return wall ? { candidates: [{ date: wall }] } : { candidates: [], error: "unrecognized" };
  }

  // 4. Explicit past relative words
  if (/^(?:yesterday|昨天|昨日|前天)$/.test(text)) {
    if (mode === "future_datetime") return { candidates: [], error: "past" };
    const offset = text === "前天" ? -2 : -1;
    const date = buildOffsetLocalDate(now, offset, 0, 0);
    return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
  }

  // 5. Relative days (+ optional time tail)
  const relDay =
    /^(today|tonight|tomorrow|tom|tmr|tmrw|day after tomorrow|今天|今早|今晚|明天|明早|后天|後天|大后天|大後天)(?:\s*(.+))?$/.exec(
      text,
    );
  if (relDay) {
    const word = relDay[1]!;
    const implicitEvening = word === "tonight" || word === "今晚";
    const tailStr = relDay[2]?.trim() ?? "";
    const tail = tailStr ? parseTimeTail(tailStr, { implicitEvening }) : null;
    if (tailStr && !tail) return null; // allow chrono fallback for phrases like "today at ..."

    let offset = 0;
    let baseHour = defaultHour;
    if (word === "today" || word === "今天" || word === "今早") {
      offset = 0;
      baseHour = defaultHour;
    } else if (implicitEvening) {
      offset = 0;
      baseHour = mode === "date_only" ? 0 : 18;
    } else if (/^(tomorrow|tom|tmr|tmrw|明天|明早)$/.test(word)) {
      offset = 1;
      baseHour = defaultHour;
    } else if (word === "day after tomorrow" || word === "后天" || word === "後天") {
      offset = 2;
      baseHour = defaultHour;
    } else {
      offset = 3;
      baseHour = defaultHour;
    }

    const hour = mode === "date_only" ? 0 : (tail?.hour ?? baseHour);
    const minute = mode === "date_only" ? 0 : (tail?.minute ?? 0);
    const date = buildOffsetLocalDate(now, offset, hour, minute);
    return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
  }

  // 6. Weekdays EN & ZH (+ optional this/next qualifier + optional time tail)
  const wdEn =
    /^(?:(this|next)\s+)?(sun(?:day)?|mon(?:day)?|tue(?:s|sday)?|wed(?:s|nesday)?|thu(?:r|rs|rsday)?|fri(?:day)?|sat(?:urday)?)(?:\s+(.+))?$/.exec(
      text,
    );
  const wdZh =
    /^(这|這|本|下)?(周[一二三四五六日天]|週[一二三四五六日天]|星期[一二三四五六日天]|礼拜[一二三四五六日天]|禮拜[一二三四五六日天])(?:\s*(.+))?$/.exec(
      text,
    );
  if (wdEn || wdZh) {
    const qualifier = wdEn ? wdEn[1] : wdZh![1];
    const token = (wdEn ? wdEn[2] : wdZh![2])!;
    const tailStr = (wdEn ? wdEn[3] : wdZh![3])?.trim() ?? "";
    const tail = tailStr ? parseTimeTail(tailStr) : null;
    if (tailStr && !tail) return null;

    const targetDow = WEEKDAY_MAP[token];
    if (targetDow === undefined) return null;

    const hour = mode === "date_only" ? 0 : (tail?.hour ?? DEFAULT_NATURAL_MORNING_HOUR);
    const minute = mode === "date_only" ? 0 : (tail?.minute ?? 0);
    const todayDow = now.getDay();

    if (qualifier === "next" || qualifier === "下") {
      // ISO Monday–Sunday week: next week starts on the coming Monday.
      const todayIso = todayDow === 0 ? 7 : todayDow;
      const targetIso = targetDow === 0 ? 7 : targetDow;
      const isoNextWeekDiff = 7 - todayIso + targetIso;
      const primary = buildOffsetLocalDate(now, isoNextWeekDiff, hour, minute);
      if (!primary) return { candidates: [], error: "unrecognized" };

      // On Sunday, "next monday" / "下周一" can mean tomorrow (start of next week)
      // or the following Monday (+8 days). Offer both so the user never guesses wrong.
      if (todayDow === 0 && targetDow === 1) {
        const following = buildOffsetLocalDate(now, isoNextWeekDiff + 7, hour, minute);
        const candidates: NaturalDateTimeCandidate[] = [
          { date: primary, disambiguation: "tomorrow_monday" },
        ];
        if (following) {
          candidates.push({ date: following, disambiguation: "following_monday" });
        }
        return { candidates };
      }
      return { candidates: [{ date: primary }] };
    }

    let diff = (targetDow - todayDow + 7) % 7;
    if (diff === 0 && mode === "future_datetime") {
      const todayCandidate = buildOffsetLocalDate(now, 0, hour, minute);
      if (!todayCandidate || todayCandidate <= now) {
        diff = 7;
      }
    }
    const date = buildOffsetLocalDate(now, diff, hour, minute);
    return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
  }

  // 7. Period anchors: next week / next month / weekend / eow / eom / eod
  const anchor =
    /^(next week|next month|weekend|this weekend|eow|end of week|eom|end of month|eod|end of day|下周(?![一二三四五六日天])|下週(?![一二三四五六日天])|下星期(?![一二三四五六日天])|下个月|下個月|下月(?!初|\d)|周末|週末|本周末|本週末|月底|下月初)(?:\s*(.+))?$/.exec(
      text,
    );
  if (anchor) {
    const word = anchor[1]!;
    const tailStr = anchor[2]?.trim() ?? "";
    const tail = tailStr ? parseTimeTail(tailStr) : null;
    if (tailStr && !tail) return null;

    const hour = (fallback: number) => (mode === "date_only" ? 0 : (tail?.hour ?? fallback));
    const minute = mode === "date_only" ? 0 : (tail?.minute ?? 0);

    if (word === "next week" || word === "下周" || word === "下週" || word === "下星期") {
      const monday = (1 - now.getDay() + 7) % 7;
      // Mirror inboxSnoozeOptions: on Sunday skip tomorrow so "next week" lands on the following Monday.
      const offset = monday < 2 ? monday + 7 : monday;
      const date = buildOffsetLocalDate(now, offset, hour(DEFAULT_NATURAL_MORNING_HOUR), minute);
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
    if (word === "next month" || word === "下个月" || word === "下個月" || word === "下月") {
      const nextMonthAnchor = new Date(now.getFullYear(), now.getMonth() + 1, 1);
      const ny = nextMonthAnchor.getFullYear();
      const nm = nextMonthAnchor.getMonth();
      const lastDayNextMonth = new Date(ny, nm + 1, 0).getDate();
      const date = buildLocalWallDate(
        ny,
        nm,
        Math.min(now.getDate(), lastDayNextMonth),
        hour(DEFAULT_NATURAL_MORNING_HOUR),
        minute,
      );
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
    if (word === "下月初") {
      const nextMonthAnchor = new Date(now.getFullYear(), now.getMonth() + 1, 1);
      const date = buildLocalWallDate(
        nextMonthAnchor.getFullYear(),
        nextMonthAnchor.getMonth(),
        1,
        hour(DEFAULT_NATURAL_MORNING_HOUR),
        minute,
      );
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
    if (
      word === "weekend" ||
      word === "this weekend" ||
      word === "周末" ||
      word === "週末" ||
      word === "本周末" ||
      word === "本週末"
    ) {
      const satOffset = (6 - now.getDay() + 7) % 7 || 7;
      const date = buildOffsetLocalDate(now, satOffset, hour(DEFAULT_NATURAL_MORNING_HOUR), minute);
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
    if (word === "eow" || word === "end of week") {
      const targetHour = hour(18);
      let friOffset = (5 - now.getDay() + 7) % 7;
      if (friOffset === 0 && mode === "future_datetime") {
        const todayTarget = buildOffsetLocalDate(now, 0, targetHour, minute);
        if (!todayTarget || todayTarget <= now) friOffset = 7;
      }
      const date = buildOffsetLocalDate(now, friOffset, targetHour, minute);
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
    if (word === "eom" || word === "end of month" || word === "月底") {
      const y = now.getFullYear();
      const m = now.getMonth();
      const lastDay = new Date(y, m + 1, 0).getDate();
      let date = buildLocalWallDate(y, m, lastDay, hour(DEFAULT_NATURAL_MORNING_HOUR), minute);
      if (date && mode === "future_datetime" && date <= now) {
        const nextMonthAnchor = new Date(y, m + 1, 1);
        const ny = nextMonthAnchor.getFullYear();
        const nm = nextMonthAnchor.getMonth();
        const nextLast = new Date(ny, nm + 1, 0).getDate();
        date = buildLocalWallDate(ny, nm, nextLast, hour(DEFAULT_NATURAL_MORNING_HOUR), minute);
      }
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
    if (word === "eod" || word === "end of day") {
      let date = buildOffsetLocalDate(now, 0, hour(18), minute);
      if (date && mode === "future_datetime" && date <= now) {
        date = buildOffsetLocalDate(now, 1, hour(18), minute);
      }
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
  }

  // 8. Explicit calendar dates: YYYY-MM-DD, YYYY-MM-DDTHH:mm, MM/DD, YYYY/MM/DD, 12月25日, 下月1号, dec 25, 25 dec
  const iso = /^(\d{4})-(\d{1,2})-(\d{1,2})(?:(?:\s+|t)(.+))?$/.exec(text);
  if (iso) {
    const y = Number(iso[1]);
    const m = Number(iso[2]) - 1;
    const d = Number(iso[3]);
    const tailStr = iso[4]?.trim() ?? "";
    const tail = tailStr ? parseTimeTail(tailStr) : null;
    if (tailStr && !tail) return { candidates: [], error: "unrecognized" };
    const date = buildLocalWallDate(
      y,
      m,
      d,
      mode === "date_only" ? 0 : (tail?.hour ?? DEFAULT_NATURAL_MORNING_HOUR),
      mode === "date_only" ? 0 : (tail?.minute ?? 0),
    );
    return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
  }

  const nextMonthDayZh = /^(?:下个月|下個月|下月)\s*(\d{1,2})\s*(?:日|号|號)(?:\s*(.+))?$/.exec(text);
  if (nextMonthDayZh) {
    const d = Number(nextMonthDayZh[1]);
    const tailStr = nextMonthDayZh[2]?.trim() ?? "";
    const tail = tailStr ? parseTimeTail(tailStr) : null;
    if (tailStr && !tail) return { candidates: [], error: "unrecognized" };
    const anchorMonth = new Date(now.getFullYear(), now.getMonth() + 1, 1);
    const date = buildLocalWallDate(
      anchorMonth.getFullYear(),
      anchorMonth.getMonth(),
      d,
      mode === "date_only" ? 0 : (tail?.hour ?? DEFAULT_NATURAL_MORNING_HOUR),
      mode === "date_only" ? 0 : (tail?.minute ?? 0),
    );
    return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
  }

  const slashOrZhDate =
    /^(?:(\d{4})\s*[年/-]\s*)?(\d{1,2})\s*(?:月|[/-])\s*(\d{1,2})\s*(?:日|号|號)?(?:\s*(.+))?$/.exec(
      text,
    );
  if (slashOrZhDate) {
    const explicitYear = slashOrZhDate[1] ? Number(slashOrZhDate[1]) : null;
    const m = Number(slashOrZhDate[2]) - 1;
    const d = Number(slashOrZhDate[3]);
    const tailStr = slashOrZhDate[4]?.trim() ?? "";
    const tail = tailStr ? parseTimeTail(tailStr) : null;
    if (tailStr && !tail) return { candidates: [], error: "unrecognized" };
    const hour = mode === "date_only" ? 0 : (tail?.hour ?? DEFAULT_NATURAL_MORNING_HOUR);
    const minute = mode === "date_only" ? 0 : (tail?.minute ?? 0);
    let y = explicitYear ?? now.getFullYear();
    let date = buildLocalWallDate(y, m, d, hour, minute);
    if (!date) return { candidates: [], error: "unrecognized" };
    const isPastYearless =
      !explicitYear && (mode === "future_datetime" ? date <= now : date < todayStart);
    if (isPastYearless) {
      y += 1;
      date = buildLocalWallDate(y, m, d, hour, minute);
    }
    return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
  }

  const enMonthFirst =
    /^(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t|tember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\s+(\d{1,2})(?:st|nd|rd|th)?(?:,?\s+(\d{4}))?(?:\s+(.+))?$/.exec(
      text,
    );
  const enDayFirst =
    /^(\d{1,2})(?:st|nd|rd|th)?\s+(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t|tember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)(?:,?\s+(\d{4}))?(?:\s+(.+))?$/.exec(
      text,
    );
  if (enMonthFirst || enDayFirst) {
    const mName = (enMonthFirst ? enMonthFirst[1] : enDayFirst![2])!;
    const d = Number(enMonthFirst ? enMonthFirst[2] : enDayFirst![1]);
    const explicitYearRaw = enMonthFirst ? enMonthFirst[3] : enDayFirst![3];
    const explicitYear = explicitYearRaw ? Number(explicitYearRaw) : null;
    const tailStr = (enMonthFirst ? enMonthFirst[4] : enDayFirst![4])?.trim() ?? "";
    const tail = tailStr ? parseTimeTail(tailStr) : null;
    if (tailStr && !tail) return null;

    const m = MONTH_MAP[mName]!;
    const hour = mode === "date_only" ? 0 : (tail?.hour ?? DEFAULT_NATURAL_MORNING_HOUR);
    const minute = mode === "date_only" ? 0 : (tail?.minute ?? 0);
    let y = explicitYear ?? now.getFullYear();
    let date = buildLocalWallDate(y, m, d, hour, minute);
    if (!date) return { candidates: [], error: "unrecognized" };
    const isPastYearless =
      !explicitYear && (mode === "future_datetime" ? date <= now : date < todayStart);
    if (isPastYearless) {
      y += 1;
      date = buildLocalWallDate(y, m, d, hour, minute);
    }
    return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
  }

  // 9. Standalone clock time or time-of-day (future_datetime mode only)
  if (mode === "future_datetime") {
    const timeOnly = parseTimeTail(text);
    if (timeOnly) {
      const passedToday =
        timeOnly.hour * 60 + timeOnly.minute <= now.getHours() * 60 + now.getMinutes();
      const date = buildOffsetLocalDate(now, passedToday ? 1 : 0, timeOnly.hour, timeOnly.minute);
      return date ? { candidates: [{ date }] } : { candidates: [], error: "unrecognized" };
    }
  }

  return null;
}

const EXPLICIT_PAST_QUALIFIER_RE =
  /(?:^|\s)(?:last|past|yesterday|ago|hier|dernier|derni[eè]re|ayer|pasad[oa]|ontem|passad[oa]|вчера|прошл\p{L}*)|(?:上个?|上周|上週|上星期|上礼拜|上禮拜|昨日|昨天|前天|先週|先月|前$)/iu;

function parseWithChrono(
  rawInput: string,
  now: Date,
  mode: "future_datetime" | "date_only",
  locale?: string,
): RawParsedCandidates | null {
  const trimmed = rawInput.trim().normalize("NFKC").replace(/\s+/g, " ");
  if (!trimmed) return null;

  const parsers = getChronoParsers(locale);
  // Prefer upcoming dates for yearless month/day and unqualified weekdays
  // (e.g. FR "vendredi", JA "金曜日"), but disable forwardDate when the user
  // explicitly asked for a past anchor ("last friday", "vendredi dernier", "昨日").
  const forwardDate = !EXPLICIT_PAST_QUALIFIER_RE.test(trimmed);

  for (const parser of parsers) {
    const results = parser.parse(trimmed, now, { forwardDate });
    if (results.length !== 1) continue;
    const match = results[0]!;
    // Strict whole-input matching: reject partial substring extractions like "hello monday".
    if (match.end) continue;
    if (match.index !== 0 || match.text.trim().length !== trimmed.length) continue;

    const start = match.start;
    const hasExplicitTime = start.isCertain("hour");
    const hasExplicitDate =
      start.isCertain("day") || start.isCertain("month") || start.isCertain("weekday");

    // In date-only mode, ignore bare clock times like "3pm" that carry no calendar date.
    if (mode === "date_only" && !hasExplicitDate) continue;

    let date: Date | null;
    if (mode === "date_only") {
      const raw = start.date();
      date = buildLocalWallDate(raw.getFullYear(), raw.getMonth(), raw.getDate(), 0, 0);
    } else if (!hasExplicitTime) {
      // Product rule: natural dates/weekdays without an explicit time default to 9:00 AM local.
      const raw = start.date();
      date = buildLocalWallDate(
        raw.getFullYear(),
        raw.getMonth(),
        raw.getDate(),
        DEFAULT_NATURAL_MORNING_HOUR,
        0,
      );
      // Only roll an unqualified weekday matching TODAY whose default 9:00 AM
      // already passed — never roll explicit past weekdays ("last friday",
      // "vendredi dernier") forward into the future.
      if (
        forwardDate &&
        date &&
        date <= now &&
        !start.isCertain("year") &&
        start.isCertain("weekday") &&
        !start.isCertain("day") &&
        raw.getFullYear() === now.getFullYear() &&
        raw.getMonth() === now.getMonth() &&
        raw.getDate() === now.getDate()
      ) {
        date = buildOffsetLocalDate(now, 7, DEFAULT_NATURAL_MORNING_HOUR, 0);
      }
    } else {
      const raw = start.date();
      date = buildLocalWallDate(
        raw.getFullYear(),
        raw.getMonth(),
        raw.getDate(),
        raw.getHours(),
        raw.getMinutes(),
      );
      if (date && !hasExplicitDate && date <= now) {
        date = buildOffsetLocalDate(now, 1, raw.getHours(), raw.getMinutes());
      }
    }

    if (!date) return { candidates: [], error: "unrecognized" };
    return { candidates: [{ date }] };
  }

  return null;
}

/**
 * Parse natural language into one or more future local Date instants.
 * Powered by `chrono-node` with a thin Multica adapter for product defaults
 * (9:00 AM bare dates, late-night day+ snapping, Sunday `next monday`
 * disambiguation, EN/ZH shorthand, strict whole-input matching, and typed errors).
 */
export function parseNaturalDateTime(
  input: string,
  now: Date,
  options: NaturalDateTimeOptions = {},
): NaturalDateTimeResult {
  const normalized = input.trim().toLowerCase().normalize("NFKC").replace(/\s+/g, " ");
  if (!normalized) return { candidates: [] };
  if (isMalformedNumericOrClock(normalized)) {
    return { candidates: [], error: "unrecognized" };
  }

  const raw =
    parseCoreRules(normalized, now, "future_datetime") ??
    parseWithChrono(input, now, "future_datetime", options.locale);

  if (!raw) return { candidates: [], error: "unrecognized" };
  if (raw.candidates.length === 0) {
    return { candidates: [], error: raw.error ?? "unrecognized" };
  }

  const maxLimit =
    options.maxDays !== undefined
      ? new Date(now.getTime() + options.maxDays * DAY_MS)
      : null;

  const valid: NaturalDateTimeCandidate[] = [];
  let firstError: NaturalTimeError | undefined;
  for (const candidate of raw.candidates) {
    const ms = candidate.date.getTime();
    if (!Number.isFinite(ms)) {
      firstError ??= "too_far";
      continue;
    }
    if (candidate.date <= now) {
      firstError ??= "past";
      continue;
    }
    if (maxLimit && candidate.date > maxLimit) {
      firstError ??= "too_far";
      continue;
    }
    valid.push(candidate);
  }

  if (valid.length === 0) {
    return { candidates: [], error: firstError ?? "unrecognized" };
  }
  return { candidates: valid };
}

/**
 * Parse natural language into one or more local calendar days ("YYYY-MM-DD").
 * Shares the same `chrono-node` + Multica adapter core as `parseNaturalDateTime`,
 * rolling yearless dates and unqualified weekdays forward to the nearest
 * upcoming day while still allowing explicit past dates.
 */
export function parseNaturalDateOnly(
  input: string,
  now: Date,
  options: NaturalDateOnlyOptions = {},
): NaturalDateOnlyResult {
  const normalized = input.trim().toLowerCase().normalize("NFKC").replace(/\s+/g, " ");
  if (!normalized) return { candidates: [] };
  if (isMalformedNumericOrClock(normalized)) {
    return { candidates: [], error: "unrecognized" };
  }

  const raw =
    parseCoreRules(normalized, now, "date_only") ??
    parseWithChrono(input, now, "date_only", options.locale);

  if (!raw) return { candidates: [], error: "unrecognized" };
  if (raw.candidates.length === 0) {
    return { candidates: [], error: raw.error ?? "unrecognized" };
  }

  const minYear = options.minYear ?? now.getFullYear() - 5;
  const maxYear = options.maxYear ?? now.getFullYear() + 5;
  const seen = new Set<string>();
  const valid: NaturalDateOnlyCandidate[] = [];
  let firstError: NaturalTimeError | undefined;

  for (const candidate of raw.candidates) {
    if (!Number.isFinite(candidate.date.getTime())) {
      firstError ??= "too_far";
      continue;
    }
    const year = candidate.date.getFullYear();
    if (year < minYear || year > maxYear) {
      firstError ??= "too_far";
      continue;
    }
    const localMidnight = new Date(
      candidate.date.getFullYear(),
      candidate.date.getMonth(),
      candidate.date.getDate(),
    );
    const dateOnly = toDateOnly(localMidnight);
    if (seen.has(dateOnly)) continue;
    seen.add(dateOnly);
    valid.push({
      dateOnly,
      date: localMidnight,
      disambiguation: candidate.disambiguation,
    });
  }

  if (valid.length === 0) {
    return { candidates: [], error: firstError ?? "unrecognized" };
  }
  return { candidates: valid };
}
