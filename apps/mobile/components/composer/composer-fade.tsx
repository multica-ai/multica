import { View } from "react-native";

/**
 * Height of the wash directly above a floating composer. Transcripts pad their
 * last row by the composer height plus this so a row can scroll clear of both.
 */
export const COMPOSER_FADE_HEIGHT = 40;

/**
 * Bottom wash behind a floating composer. Theme-token bands stacked from almost
 * clear at the top to solid `background` at the bottom, so content dissolves
 * into the page before it reaches the composer's gutters. Bands rather than a
 * gradient keep this free of a new native dependency.
 */
export function ComposerFade() {
  const bands = [0.1, 0.24, 0.4, 0.58, 0.78, 1];
  return (
    <View pointerEvents="none" className="flex-1 justify-end">
      {bands.map((opacity, index) => (
        <View key={index} className="flex-1 bg-background" style={{ opacity }} />
      ))}
    </View>
  );
}
