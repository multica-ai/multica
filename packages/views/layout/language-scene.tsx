import { Fragment, type ReactNode } from "react";
import type { SupportedLocale } from "@multica/core/i18n";
import "./language-scene.css";

type SceneProps = { locale: SupportedLocale };

// Stable geometry keeps the foliage and birds still across React renders.
const repeat = (length: number, fn: (index: number) => ReactNode) =>
  Array.from({ length }, (_, i) => <Fragment key={i}>{fn(i)}</Fragment>);
const variation = (i: number) => Math.sin(i * 123.45) * 0.5 + 0.5;
function Grove({ pink = false }: { pink?: boolean }) {
  const c = pink
    ? ["#9a5362", "#c97883", "#e799a3", "#ffc2be", "#ffdfd1"]
    : ["#203e38", "#385843", "#597447", "#869348", "#b4b35e"];
  return (
    <g id={pink ? "trip-blossom" : "trip-tree"}>
      <path d="M0 2L-1-13 1-8 5-14 1-6 2 1" fill="#5f4334" />
      {repeat(35, (i) => (
        <ellipse
          cx={Math.cos(i * 4) * variation(i) * 10}
          cy={-8 - variation(i * 3) * 8 - i * 0.1}
          rx={3.1 - i * 0.04}
          ry={2.7 - i * 0.03}
          fill={c[Math.floor(i / 7)]}
        />
      ))}
    </g>
  );
}

function Pagoda({ x, scale = 1, korea = false }: { x: number; scale?: number; korea?: boolean }) {
  return (
    <g transform={`translate(${x} 108) scale(${scale})`}>
      {!korea && <path d="M-1-43L0-69 1-43" fill="#5f5148" />}
      {!korea && repeat(6, (i) => <circle cy={-53 - i * 1.5} r={1.3 - i * 0.1} fill="#987146" />)}
      {repeat(korea ? 2 : 5, (i) => (
        <g transform={`translate(0,${-i * 9}) scale(${1 - i * 0.072} 1)`}>
          <path d="M-9 1V-10H9V1" fill="#a4412c" />
          <path d="M0 1V-9H9V1" fill="#682e25" />
          <path d="M-8-1V-6H7V-1" fill="#312f2f" />
          {repeat(6, (j) => (
            <path d={`M${-8 + 3 * j} 0v-8`} stroke="#e77448" strokeWidth="1.3" />
          ))}
          <path d="M-10-1H10M-11-3H11" stroke="#e5a260" strokeWidth=".8" />
          <path d="M-16-10Q-8-9 0-18Q8-9 16-10L10-6H-10Z" fill={korea ? "#24615b" : "#303e45"} />
          <path d="M-16-10Q-8-9 0-18Q-2-11-5-9Z" fill="#819496" />
          <path d="M-16-10Q0-7 16-10" stroke="#b99558" fill="none" />
        </g>
      ))}
    </g>
  );
}

function Block({
  x,
  h,
  w = 13,
  c = "#ad8269",
  roof = false,
}: {
  x: number;
  h: number;
  w?: number;
  c?: string;
  roof?: boolean;
}) {
  return (
    <g transform={`translate(${x} ${108 - h})`}>
      <rect width={w} height={h} fill={c} />
      <path d={`M${w * 0.6} 0H${w}v${h}H${w * 0.6}`} fill="#162845" opacity=".35" />
      <path d={`M0 0h${w}M0 2h${w}`} stroke="#eed9b3" strokeWidth=".8" />
      {roof && <path d={`M-1 0L2-6H${w - 2}L${w + 1} 0`} fill="#495867" />}
      <rect y="2" width={w} height={h - 2} fill="url(#trip-windows)" opacity=".82" />
    </g>
  );
}

// The distant landmark rises first, followed by the street and trees.
function Horizon({ locale }: SceneProps) {
  if (locale === "ja")
    return (
      <>
        <path d="M33 107Q141 97 181 21L189 20 194 22Q225 76 264 84V110Z" fill="url(#trip-fuji)" />
        <path
          d="M66 103Q147 89 183 25L150 79 170 57 156 80 130 95 180 86 177 94Z"
          fill="#a0b8c9"
          opacity=".58"
        />
        <path
          d="M190 26L198 62 205 73 207 78 206 63 228 88 238 84 220 69 200 39Z"
          fill="#334d71"
          opacity=".38"
        />
        <path
          d="M161 51Q173 37 181 21L189 20 194 22 215 52 203 45 206 54 198 47 195 53 189 40 186 55 185 47 180 51 182 40 173 52 175 44Z"
          fill="#faf4e8"
        />
        <path d="M189 20L194 22 215 52 203 45 206 54 198 47 195 53 189 40Z" fill="#c5d3df" />
        <path d="M179 24L169 43 183 28 186 36 188 22Z" fill="white" />
      </>
    );
  if (locale === "en")
    return (
      <>
        {repeat(8, (i) => (
          <Block x={132 + i * 13} w={15} h={24 + variation(i) * 31} c={i % 2 ? "#a29e94" : "#8091a5"} />
        ))}
        <path d="M155 108V47H158V39H161V29H164L166 9 168 29H171V39H174V47H177V108" fill="#bd9f82" />
        <path d="M166 29H171V39H174V47H177V108H166" fill="#766559" />
        {repeat(7, (i) => (
          <path stroke={i % 2 ? "#e7ca9d" : "#534a47"} d={`M${157 + i * 3} 49v56`} />
        ))}
        <path d="M188 106V40L196 19 207 38V106" fill="#72879c" />
        <path d="M196 19L207 38V106H198" fill="#415572" />
        <path d="M196 21V6" stroke="#8a8a87" />
        {repeat(16, (i) => (
          <path d={`M188 ${41 + i * 4}h19`} stroke="#b4cad2" strokeWidth=".8" />
        ))}
        <Block x={211} w={17} h={56} c="#a2856c" />
      </>
    );
  if (locale === "fr")
    return (
      <g transform="translate(52 5) scale(.86 .95)" fill="#785644">
        <path
          fillRule="evenodd"
          d="M151 109Q180 77 183 16H187Q191 78 219 109H204C197 86 173 86 166 109ZM175 79H195L185 43Z"
        />
        <path d="M185 5V22M169 71H201M173 63H197M160 88H210M180 21H190" stroke="#543c38" strokeWidth="2" />
        {repeat(13, (i) => (
          <path
            stroke="#e4b67d"
            strokeWidth=".8"
            d={`M${182 - i * i * 0.12} ${24 + i * 5}l${6 + i * i * 0.24} 4m0-4l-${6 + i * i * 0.24} 4`}
          />
        ))}
        <path
          d="M165 93Q185 87 205 93M157 102L166 91M212 102L204 91"
          fill="none"
          stroke="#d8a673"
          strokeWidth="2"
        />
      </g>
    );
  if (locale === "zh-Hant" || locale === "ko")
    return (
      <>
        <path d="M90 108L150 64 159 66 182 48 191 54 209 42 250 70V110" fill="url(#trip-fuji)" />
        {locale === "zh-Hant" ? (
          <g fill="#468b87">
            <path d="M179 109L185 31 189 8 193 31 199 109" fill="#646f79" />
            {repeat(8, (i) => (
              <g transform={`translate(189 ${92 - i * 8})`}>
                <path d="M-8 0L-10-8H10L8 0" />
                <path d="M0 0V-8H10L8 0" fill="#255e67" />
                <path d="M-9-7H9M-8-4H8" stroke="#bdd7c6" strokeWidth=".7" />
              </g>
            ))}
          </g>
        ) : (
          <g>
            <path d="M182 66L185 7 188 66" fill="#d5cec6" />
            <path d="M185 8V25" stroke="#db573a" strokeWidth="2" />
            <path d="M178 27H192V36H178" fill="#425465" />
            <path d="M177 29H193M179 34H191" stroke="#e2a884" />
            <path d="M89 110Q154 95 183 55Q193 52 246 100V110" fill="#56766f" />
          </g>
        )}
      </>
    );
  if (locale === "zh-Hans")
    return (
      <>
        {repeat(8, (i) => (
          <Block x={132 + i * 12} h={20 + variation(i) * 23} c="#8094a5" />
        ))}
        <path d="M193 105L199 29 210 18 206 106" fill="#7392a3" />
        <path d="M201 105L210 18 207 69 212 106" fill="#476581" />
        {repeat(18, (i) => (
          <path stroke="#d6ebec" strokeWidth=".65" d={`M${199 - i * 0.32} ${30 + i * 4}l10 -4`} />
        ))}
        <path d="M152 108L169 52 181 108M169 20V81" fill="none" stroke="#97959b" strokeWidth="4" />
        <path d="M169 5V42" stroke="#ba515c" strokeWidth="1.5" />
        {[22, 43, 75].map((y, i) => (
          <circle key={y} cx="169" cy={y} r={[3, 7, 11][i]} fill="url(#trip-orb)" stroke="#e4bdac" />
        ))}
      </>
    );
  if (locale === "pt-BR")
    return (
      <>
        <path d="M60 109Q125 89 130 65Q142 38 155 72L182 99 186 110" fill="url(#trip-fuji)" />
        <path d="M120 109Q163 91 168 72L178 64 189 59 211 58 232 83 249 92V111" fill="#426e60" />
        <g transform="translate(21 0)">
          <path d="M179 64L184 33 162 27 163 23 184 24 194 24 215 23 216 27 194 34 199 64Z" fill="#adbbb6" />
          <circle cx="189" cy="18" r="5" fill="#a1afa9" />
          <path d="M189 24V62H199L194 34 216 27 215 23" fill="#6d8587" />
          <path d="M181 61L187 32 164 26" fill="none" stroke="#f6ebcf" strokeWidth="2" />
        </g>
      </>
    );
  if (locale === "ru")
    return (
      <>
        {repeat(5, (i) => (
          <g transform={`translate(${140 + i * 17} ${[63, 44, 24, 50, 65][i]})`}>
            <Block x={-1} w={16} h={108} c="#ae4d36" />
            <path d="M-2 2H16M-2 9H16M-3 14H17" stroke="#f7d3a0" strokeWidth="2" />
            <path d="M8-23V-8M5-19H11" stroke="#be8936" />
            <path
              d="M1 0Q-9-9 8-16Q24-8 15 0Z"
              fill={["#be3530", "#437873", "#daa440", "#469b8b", "#a22f2a"][i]}
            />
            {repeat(4, (j) => (
              <path
                stroke="#ffe6b3"
                fill="none"
                strokeWidth="1.7"
                d={`M8-15Q${-9 + j * 11}-9 ${2 + j * 4} 0`}
              />
            ))}
          </g>
        ))}
      </>
    );
  return (
    <g>
      {repeat(6, (i) => (
        <g transform={`translate(${146 + i * 13} ${[49, 34, 16, 25, 36, 49][i]})`}>
          <path d="M-8 95L-5 26 0 1 5 26 8 95" fill={i % 2 ? "#bf8552" : "#e2b37d"} />
          {repeat(7, (k) => (
            <path d={`M-2 ${26 + 6 * k}v4m4 0v-4`} stroke="#5d4741" strokeWidth="1.8" />
          ))}
          <circle r="3" fill={i % 2 ? "#cd5437" : "#d49c31"} />
        </g>
      ))}
      <path d="M135 105L154 62 168 73 181 50 201 76 212 66 227 108" fill="#ba8053" />
      {repeat(5, (i) => (
        <path d={`M${151 + i * 13} 105v-15l4-10 4 10v15`} fill="#664436" />
      ))}
    </g>
  );
}

function Near({ locale }: SceneProps) {
  return (
    <>
      {locale === "ja" ? (
        <>
          <Pagoda x={204} scale={0.88} />
          <g transform="translate(162 106)">
            <path
              d="M-10 2L-8-20M10 2L8-20M-15-13H15M-17-19Q0-17 17-19"
              fill="none"
              stroke="#bd3723"
              strokeWidth="3"
            />
            <path d="M-19-22Q0-19 19-22L16-20Q0-17-16-20" fill="#30393a" />
            <path d="M-2-19H2V-13H-2" fill="#9a6224" />
          </g>
        </>
      ) : locale === "ko" ? (
        <>
          <Pagoda x={184} korea scale={1.55} />
        </>
      ) : (
        <>
          {repeat(8, (i) => (
            <Block
              x={122 + i * 15}
              h={8 + Math.round(variation(i + 6) * (locale === "fr" ? 20 : 14))}
              w={16}
              c={["#ba7050", "#e5bb8e", "#778f95", "#b98e77"][i % 4]}
              roof={locale === "fr" || locale === "es"}
            />
          ))}
          {locale === "en" && (
            <g transform="translate(143 107)" fill="#4c958c">
              <path d="M-11 1V-7H9V1M-7-7L-4-30 -10-42 -6-43 0-34 6-29 9-32 10-23 5-21 6-7" />
              <path d="M-4-30L-2-16 3-26 0-7H-6" fill="#86bfaa" />
              <circle cy="-36" r="3.4" />
              <path d="M0-35L-7-39 -3-38 -5-42 -1-39 0-44 1-39 5-42 3-38 7-39Z" />
              <path d="M-10-42L-12-47H-5L-7-42" />
              <path d="M-11-47L-9-54 -6-47" fill="#e6a044" />
            </g>
          )}
        </>
      )}
      {repeat(10, (i) => (
        <use
          href={
            (locale === "ja" || locale === "ko") && [2, 6, 7].includes(i) ? "#trip-blossom" : "#trip-tree"
          }
          transform={`translate(${161 + i * 9} ${109 - (i % 3)}) scale(${0.35 + 0.65 * variation(i * 4)})`}
        />
      ))}
    </>
  );
}

function Vehicle({ locale }: SceneProps) {
  if (locale === "ja" || locale === "ko" || locale === "zh-Hant")
    return (
      <g>
        <path d="M-124 0V-8H18Q27-8 31-5L44-1Q46 0 43 0" fill="#f3f4f5" stroke="#8d9aa5" strokeWidth=".55" />
        <path d="M-124-2H40" stroke="#3264a9" strokeWidth=".9" />
        <path d="M21-7H27L35-4H28Z" fill="#263958" />
        {repeat(4, (i) => (
          <g transform={`translate(${-123 + i * 36} 0)`}>
            <path d="M0-8V0M3-7V-1H5V-7Z" fill="none" stroke="#818890" strokeWidth=".6" />
            {repeat(6, (j) => (
              <rect x={7 + 4 * j} y="-6.3" width="2.8" height="2.3" rx=".6" fill="#4b607e" />
            ))}
          </g>
        ))}
      </g>
    );
  if (locale === "zh-Hans" || locale === "pt-BR")
    return (
      <g>
        <path d="M-16-6H17L12-1H-11" fill="#313b4c" />
        <path d="M-10-7L-8-13H8L11-7" fill="#e1d6bc" />
        <path d="M-8-10H8" stroke="#406485" strokeWidth="2" />
        <path d="M-12-6H14" stroke="#cd573a" strokeWidth="1.5" />
        <path d="M1-12V-19" stroke="#4f6674" />
      </g>
    );
  return (
    <g>
      <path
        d="M-12-2V-7L-6-8 -3-12H5L9-8 14-6 15-2"
        fill={locale === "en" ? "#ffb42d" : "#c54939"}
        stroke="#67412b"
        strokeWidth=".7"
      />
      <path d="M-4-8L-2-11H4L7-8Z" fill="#354759" />
      <path d="M0-8V-11M-11-4H14" stroke="#fff1cb" strokeWidth=".7" />
      {[-7, 9].map((x) => (
        <circle key={x} cx={x} cy="-2.4" r="2" stroke="#292838" strokeWidth="1.5" fill="#a9b4b4" />
      ))}
    </g>
  );
}

export function LanguageScene({ locale, onFinish }: SceneProps & { onFinish: () => void }) {
  const pink = ["ja", "ko"].includes(locale);
  return (
    <svg
      className="language-scene"
      aria-hidden="true"
      viewBox="0 0 250 116"
      preserveAspectRatio="xMaxYMax slice"
    >
      <defs>
        <Grove />
        {pink && <Grove pink />}
        <pattern id="trip-windows" width="9" height="12" patternUnits="userSpaceOnUse">
          {repeat(9, (i) => (
            <rect
              x={1 + (i % 3) * 3}
              y={1 + Math.floor(i / 3) * 4}
              width={1.5}
              height={2.4}
              fill={variation(i) > 0.7 ? "#ffdd91" : "#314054"}
            />
          ))}
        </pattern>
        <linearGradient id="trip-fuji" x2="0" y2="1">
          <stop stopColor="#425c86" />
          <stop offset=".6" stopColor="#809ab6" />
          <stop offset="1" stopColor="#dfebef" stopOpacity=".15" />
        </linearGradient>
        <radialGradient id="trip-orb" cx=".32" cy=".27" r=".7">
          <stop stopColor="#f5d1c9" />
          <stop offset=".6" stopColor="#bb5368" />
          <stop offset="1" stopColor="#6f4167" />
        </radialGradient>
        <linearGradient id="trip-road">
          <stop stopColor="#8491a4" stopOpacity=".25" />
          <stop offset=".6" stopColor="#8397a6" />
          <stop offset="1" stopColor="#485b67" />
        </linearGradient>
      </defs>
      <g className="trip-far" onAnimationEnd={onFinish}>
        <Horizon locale={locale} />
      </g>
      <g className="trip-air">
        {pink
          ? repeat(26, (i) => (
              <g
                transform={`translate(${70 + variation(i * 11) * 185},${-48 + variation(i) * 112}) rotate(${i * 68})`}
              >
                <ellipse rx={1.7} ry=".8" fill={i % 3 ? "#f3a4b7" : "#de7792"} />
              </g>
            ))
          : repeat(6, (i) => (
              <path
                transform={`translate(${99 + variation(6 * i) * 35} ${11 + variation(i) * 40}) scale(${0.6 + 0.45 * variation(i + 7)}) rotate(${10 * i - 30})`}
                d="M-6 0Q-1 0 0 3Q1-1 5-2Q2 0 0 5Q-1 2-6 0"
                fill="#85919b"
              />
            ))}
      </g>
      <g className="trip-near">
        <Near locale={locale} />
      </g>
      <g className="trip-road">
        <path d="M0 108H250V116H0" fill="url(#trip-road)" />
        <path d="M0 108H250M0 114H250" stroke="#5c6a7a" opacity=".6" />
        {["pt-BR", "zh-Hans"].includes(locale) ? (
          repeat(16, (i) => <path stroke="#dae3ec" d={`M${variation(i) * 240} ${109 + (i % 7)}h11`} />)
        ) : (
          <path d="M0 111H250" stroke="#f0dcb9" strokeDasharray="10 8" opacity=".7" />
        )}
      </g>
      <g className={pink || locale === "zh-Hant" ? "trip-train" : "trip-vehicle"}>
        <Vehicle locale={locale} />
      </g>
    </svg>
  );
}
