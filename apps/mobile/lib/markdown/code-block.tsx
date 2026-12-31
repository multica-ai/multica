/**
 * Fenced code block. Three pieces stacked:
 *
 *   ┌───────────────────────────────┐
 *   │ TS                       ⎘    │  ← header: lang label + copy button
 *   ├───────────────────────────────┤
 *   │ const x = 1;                  │  ← code, horizontal-scroll, selectable
 *   └───────────────────────────────┘
 *
 * Two render paths:
 *
 *   1. Known language + Shiki ready: token runs from `codeToTokensBase`,
 *      each token as its own `<Text>` with theme color via inline
 *      `style.color`. Tokens sit in a non-wrapping row so a horizontal
 *      scroll on iOS keeps the glyphs painted through the line end.
 *
 *   2. Unknown language, engine unavailable, or first frame before init
 *      finishes: plain `<Text>` of the raw source. Visually identical to
 *      pre-Shiki behavior.
 *
 * Theme tracks `useColorScheme()` so the palette flips with system dark
 * mode without a remount.
 *
 * Copy button is PERSISTENTLY visible (no hover on touch). Tap copies the
 * raw code to the system clipboard, plays a light haptic, and flips to a
 * check mark for 2s — iOS does not surface a system notice on clipboard
 * write, so we own the feedback.
 */
import { useEffect, useRef, useState } from "react";
import { Platform, Pressable, Text as RNText, View } from "react-native";
import { ScrollView } from "react-native-gesture-handler";
import * as Clipboard from "expo-clipboard";
import * as Haptics from "expo-haptics";
import Svg, { Path, Rect } from "react-native-svg";
import { Text } from "@/components/ui/text";
import { THEME } from "@/lib/theme";
import { useColorScheme } from "@/lib/use-color-scheme";
import { useT } from "@/lib/i18n";
import {
  CODE_BLOCK_CONTAINER_CLASS,
  CODE_BLOCK_LANG_LABEL_CLASS,
  CODE_BLOCK_TEXT_CLASS,
} from "./tokens";
import {
  highlight,
  resolveLang,
  SHIKI_THEME_DARK,
  SHIKI_THEME_LIGHT,
  type HighlightedLine,
} from "./shiki";

interface Props {
  code: string;
  lang?: string;
  /**
   * When `false`, opts the code lines out of RN `<Text selectable>` so the
   * UIKit long-press selection magnifier doesn't compete with an outer
   * Pressable's onLongPress. Default true preserves the reader-surface
   * behaviour (issue description / chat message code blocks where users
   * expect to be able to copy via selection). See `Markdown.selectable`
   * for the full rationale.
   */
  selectable?: boolean;
}

export function CodeBlock({ code, lang, selectable = true }: Props) {
  const { isDarkColorScheme } = useColorScheme();
  const theme = isDarkColorScheme ? SHIKI_THEME_DARK : SHIKI_THEME_LIGHT;
  const resolvedLang = resolveLang(lang);
  const [highlighted, setHighlighted] = useState<{
    code: string;
    lang: string;
    theme: string;
    lines: HighlightedLine[];
  } | null>(null);
  const lines =
    highlighted?.code === code &&
    highlighted.lang === resolvedLang &&
    highlighted.theme === theme
      ? highlighted.lines
      : null;

  useEffect(() => {
    if (!resolvedLang) return;
    let cancelled = false;
    void highlight(code, resolvedLang, theme).then((result) => {
      if (!cancelled && result) {
        setHighlighted({ code, lang: resolvedLang, theme, lines: result });
      }
    });
    return () => {
      cancelled = true;
    };
  }, [code, resolvedLang, theme]);

  return (
    <View className={CODE_BLOCK_CONTAINER_CLASS}>
      <CodeBlockHeader code={code} lang={lang} />
      {/* RNGH ScrollView so horizontal drags still win inside FlashList +
          Pressable on iOS. RN's horizontal ScrollView defaults to flexGrow: 1;
          in a recycled, self-sized chat bubble that lets the child outgrow
          the FlashList cell instead of sizing to its code. */}
      <ScrollView
        horizontal
        nestedScrollEnabled
        style={{ flexGrow: 0, width: "100%" }}
      >
        {lines ? (
          <HighlightedCode lines={lines} selectable={selectable} />
        ) : (
          <PlainCode code={code} selectable={selectable} />
        )}
      </ScrollView>
    </View>
  );
}

function PlainCode({
  code,
  selectable,
}: {
  code: string;
  selectable: boolean;
}) {
  return (
    <Text className={CODE_BLOCK_TEXT_CLASS} selectable={selectable}>
      {code}
    </Text>
  );
}

const CODE_FONT_FAMILY = Platform.select({
  ios: "Menlo",
  default: "monospace",
});

function expandTabs(content: string): string {
  return content.replace(/\t/g, "    ");
}

function HighlightedCode({
  lines,
  selectable,
}: {
  lines: HighlightedLine[];
  selectable: boolean;
}) {
  const { isDarkColorScheme } = useColorScheme();
  const foreground = isDarkColorScheme
    ? THEME.dark.foreground
    : THEME.light.foreground;
  // Nested <Text> runs lose their glyph layer after a horizontal scroll on
  // iOS, so each token is its own un-nested Text in a non-wrapping row.
  // Tabs are expanded first: a tab inside a standalone Text uses that
  // node's origin, which opens large gaps between tokens.
  // An empty line gets a single space so it still occupies a row's height.
  return (
    <View>
      {lines.map((line, i) => (
        <View
          key={i}
          style={{ flexDirection: "row", alignItems: "flex-start" }}
        >
          {line.tokens.length === 0 ? (
            <RNText
              selectable={selectable}
              style={{
                flexShrink: 0,
                fontFamily: CODE_FONT_FAMILY,
                fontSize: 13,
                lineHeight: 20,
                color: foreground,
              }}
            >
              {" "}
            </RNText>
          ) : (
            line.tokens.map((t, j) => (
              <RNText
                key={j}
                selectable={selectable}
                style={{
                  flexShrink: 0,
                  fontFamily: CODE_FONT_FAMILY,
                  fontSize: 13,
                  lineHeight: 20,
                  color: t.color ?? foreground,
                }}
              >
                {expandTabs(t.content)}
              </RNText>
            ))
          )}
        </View>
      ))}
    </View>
  );
}

function CodeBlockHeader({ code, lang }: Props) {
  const { isDarkColorScheme } = useColorScheme();
  const theme = isDarkColorScheme ? THEME.dark : THEME.light;
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const { t } = useT("editor");

  // Cancel pending reset on unmount so an in-flight setTimeout doesn't fire
  // setState on a dead component.
  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const onCopy = async () => {
    try {
      await Clipboard.setStringAsync(code);
      void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Light);
      setCopied(true);
      if (timerRef.current) clearTimeout(timerRef.current);
      timerRef.current = setTimeout(() => setCopied(false), 2000);
    } catch {
      // Clipboard write failed (extremely rare on iOS). Silent — no
      // recovery path beats a confusing toast.
    }
  };

  return (
    <View className="flex-row items-center justify-between mb-1">
      {lang ? (
        // flex-1 + mr-2 + numberOfLines guarantees the copy button never gets
        // pushed off-screen by a long language alias (e.g. `typescript-react-native`).
        <Text
          className={`${CODE_BLOCK_LANG_LABEL_CLASS} flex-1 mr-2`}
          numberOfLines={1}
        >
          {lang}
        </Text>
      ) : (
        <View className="flex-1" />
      )}
      <Pressable
        onPress={onCopy}
        hitSlop={8}
        accessibilityRole="button"
        accessibilityLabel={copied ? t("code.copied") : t("code.copy")}
      >
        {copied ? (
          <CheckIcon color={theme.success} />
        ) : (
          <CopyIcon color={theme.mutedForeground} />
        )}
      </Pressable>
    </View>
  );
}

// Inline SVG icons. react-native-svg primitives don't accept className via
// NativeWind, so colors are passed in as props from the parent — which
// reads them from `THEME[scheme]` so light/dark tracks the app theme.

function CopyIcon({ color }: { color: string }) {
  return (
    <Svg width={14} height={14} viewBox="0 0 16 16" fill="none">
      <Rect
        x={5}
        y={5}
        width={9}
        height={9}
        rx={1.5}
        stroke={color}
        strokeWidth={1.4}
      />
      <Path
        d="M11 4.5V3.5A1.5 1.5 0 0 0 9.5 2H3.5A1.5 1.5 0 0 0 2 3.5v6A1.5 1.5 0 0 0 3.5 11h1"
        stroke={color}
        strokeWidth={1.4}
        strokeLinecap="round"
      />
    </Svg>
  );
}

function CheckIcon({ color }: { color: string }) {
  return (
    <Svg width={14} height={14} viewBox="0 0 16 16" fill="none">
      <Path
        d="M3.5 8.5L6.5 11.5L12.5 5"
        stroke={color}
        strokeWidth={1.6}
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </Svg>
  );
}
