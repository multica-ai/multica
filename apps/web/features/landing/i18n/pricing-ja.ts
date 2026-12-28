import type { PricingDict } from "./types";

export const jaPricingCopy: PricingDict = {
  eyebrow: "料金",
  title: "支払うのはチームの人数分。エージェントは使い放題。",
  launchOffer: { badge: "リリース特典", text: "{date}までに年払いで契約すると初年度 30% オフ" },
  billing: { label: "支払い周期", yearly: "年払い", monthly: "月払い", save: "20% お得" },
  teamSize: {
    label: "チーム人数",
    inputLabel: "チームメンバー数",
    decrease: "チーム人数を減らす",
    increase: "チーム人数を増やす",
    membersUnit: "人",
    totalCadence: "/ 月（{count}人合計）",
    unitBreakdown: "1 人あたり {unit} · {note}",
    overFreeLimit: "Free は最大 2 人までです",
    scaleCheaperHint: "{count}人のチームでは、メンバー無制限の Scale が Business よりお得です。",
  },
  recommended: "おすすめ",
  included: "含まれる",
  notIncluded: "含まれない",
  yearlyNote: "月払いの場合 {price}",
  monthlyNote: "年払いの場合は月 {price}",
  firstYear: "初年度は月 {price}",
  plans: {
    free: {
      name: "Free",
      audience: "個人や少人数チームで無料スタート。クレジットカード不要。",
      cadence: "ずっと無料",
      cta: "無料で始める",
      ctaNote: "クレジットカード不要",
      includes: "含まれるもの",
      features: [
        { label: "メンバー最大 2 人" },
        { label: "エージェント、ランタイム、スクワッド、スキルは無制限" },
        { label: "タスク、プロジェクト、実行履歴は無制限" },
        { label: "オートパイロットの実行 月 200 回" },
        { label: "アプリ呼び出し 月 100 回" },
        { label: "1 GB のストレージ" },
        { label: "利用状況ダッシュボード 30 日分" },
      ],
    },
    pro: {
      name: "Pro",
      audience: "毎日リリースするチームのために、制限を外します。",
      cadence: "1 人あたり / 月",
      cta: "始める",
      ctaNote: "いつでも解約可能",
      includes: "含まれるもの",
      features: [
        { label: "メンバー無制限" },
        { label: "エージェント、ランタイム、スクワッド、スキルは無制限" },
        { label: "タスク、プロジェクト、実行履歴は無制限" },
        { label: "オートパイロットの実行 1 人あたり月 1,000 回" },
        { label: "アプリ呼び出し 1 人あたり月 500 回" },
        { label: "1 人あたり 10 GB のストレージ" },
        { label: "利用状況ダッシュボード 90 日分" },
      ],
    },
    business: {
      name: "Business",
      audience: "チームが大きくなっても、誰が何を見て使えるかを管理できます。",
      cadence: "1 人あたり / 月",
      cta: "14 日間無料で試す",
      ctaNote: "クレジットカード不要 ·",
      ctaNoteLink: "営業に相談",
      includes: "Pro のすべてに加えて",
      features: [
        { label: "非公開プロジェクト" },
        { label: "無料ゲスト最大 50 人" },
        { label: "エージェント、ランタイム、スキルを特定のメンバーに共有" },
        { label: "チームのアプリアカウント" },
        { label: "コメントのシークレットスキャン" },
        { label: "優先メールサポート" },
        { label: "オートパイロットの実行 1 人あたり月 3,000 回" },
        { label: "アプリ呼び出し 1 人あたり月 1,500 回" },
        { label: "1 人あたり 100 GB のストレージ" },
        { label: "利用状況ダッシュボード 365 日分" },
      ],
    },
    scale: {
      name: "Scale",
      audience: "人数を数えない Business。全社導入に最適。",
      cadence: "/ 月 · メンバー無制限",
      cta: "始める",
      ctaNote: "いつでも解約可能",
      includes: "Business のすべてに加えて",
      features: [
        { label: "メンバー無制限（シート課金なし）" },
        { label: "無料ゲスト最大 50 人" },
        { label: "オートパイロットの実行 月 50,000 回（共有）" },
        { label: "アプリ呼び出し 月 25,000 回（共有）" },
        { label: "2 TB のストレージ（共有）" },
        { label: "利用状況ダッシュボード 365 日分" },
      ],
    },
  },
  enterprise: {
    name: "Enterprise",
    title: "SAML SSO、監査ログ、セルフホストが必要ですか？",
    badge: "Enterprise · 年間契約",
    body: "SAML SSO・SCIM、監査ログ、データ保持・削除ポリシー、IP 許可リスト、独自ブランドとドメイン、セルフホスト導入、専任サポートを提供します。",
    cta: "営業に問い合わせる",
  },
  selfHost: {
    title: "Multica をセルフホストしますか？",
    body: "コミュニティ版は、組織内での利用なら無料です。Enterprise では SSO、監査ログ、独自のブランド、セルフホスト環境へのサポートが加わります。",
    contactSales: "営業に問い合わせる",
    licensing: "ライセンス",
  },
  compare: {
    title: "プランを比較",
    lead: "エージェントはどのプランでも無制限。Pro は制限を外し、Business は管理機能を加え、Scale は全社向け定額で Business の全機能を提供します。",
    groups: [
      {
        title: "チーム",
        rows: [
          { label: "メンバー", cells: ["2 人まで", "無制限", "無制限", "無制限（定額）", "無制限"] },
          { label: "ゲスト", hint: "閲覧とコメントのみ、無料、席を使わない", cells: [false, false, "最大 50 人", "最大 50 人", "要相談"] },
          { label: "タスク、プロジェクト、実行履歴", cells: ["無制限", "無制限", "無制限", "無制限", "無制限"] },
          { label: "ファイルストレージ", cells: ["1 GB", "1 人あたり 10 GB", "1 人あたり 100 GB", "2 TB（共有）", "要相談"] },
        ],
      },
      {
        title: "エージェントと自動化",
        rows: [
          { label: "エージェント、ランタイム、スクワッド、スキル", cells: ["無制限", "無制限", "無制限", "無制限", "無制限"] },
          { label: "自分で開始した実行", cells: ["無制限", "無制限", "無制限", "無制限", "無制限"] },
          {
            label: "オートパイロットの実行",
            hint: "ワークスペース内で共有",
            cells: ["月 200 回", "1 人あたり月 1,000 回", "1 人あたり月 3,000 回", "月 50,000 回", "要相談"],
          },
          { label: "オートパイロットの追加実行", cells: [false, "1,000 回 $10", "1,000 回 $10", "1,000 回 $10", "要相談"] },
          {
            label: "アプリ呼び出し",
            hint: "接続したアプリでエージェントが行う呼び出し",
            cells: ["月 100 回", "1 人あたり月 500 回", "1 人あたり月 1,500 回", "月 25,000 回", "要相談"],
          },
        ],
      },
      {
        title: "分析",
        rows: [
          { label: "利用状況ダッシュボードの期間", cells: ["30 日", "90 日", "365 日", "365 日", "要相談"] },
        ],
      },
      {
        title: "アクセスと管理",
        rows: [
          { label: "非公開プロジェクト", cells: [false, false, true, true, true] },
          { label: "特定のメンバーにエージェントを共有", cells: [false, false, true, true, true] },
          { label: "特定のメンバーにランタイムを共有", cells: [false, false, true, true, true] },
          { label: "スキルの閲覧を特定のメンバーに限定", cells: [false, false, true, true, true] },
          { label: "チームのアプリアカウント", cells: [false, false, true, true, true] },
        ],
      },
      {
        title: "セキュリティと管理者",
        rows: [
          { label: "管理者ロール", cells: [true, true, true, true, true] },
          {
            label: "コメントのシークレットスキャン",
            hint: "コメントに貼られたキーやトークンを検出し、通知またはマスク",
            cells: [false, false, true, true, true],
          },
          { label: "SAML SSO と SCIM", cells: [false, false, false, false, true] },
          { label: "監査ログ", cells: [false, false, false, false, true] },
          { label: "データの保持・削除と IP 許可リスト", cells: [false, false, false, false, true] },
          { label: "独自のブランドとドメイン", cells: [false, false, false, false, true] },
          { label: "セルフホストでの導入", cells: [false, false, false, false, true] },
        ],
      },
      {
        title: "支払いとサポート",
        rows: [
          { label: "支払い方法", cells: ["—", "カード", "カード", "カード", "請求書と発注書"] },
          { label: "サポート", cells: ["コミュニティ", "メール", "優先メール", "優先メール", "専任"] },
        ],
      },
    ],
  },
  faq: {
    title: "よくある質問",
    items: [
      {
        question: "エージェントはメンバーとして数えられますか？",
        answer:
          "いいえ。Pro と Business はチームの人数分だけ、Scale はワークスペース全体で定額です。エージェント、ランタイム、スクワッド、スキルはどのプランでも無制限です。",
      },
      {
        question: "Business ではなく Scale を選ぶ目安は？",
        answer:
          "Scale は Business とまったく同じ機能を備え、メンバー無制限の定額（年払い $299/月、月払い $375/月）とワークスペース共有の固定枠（月 50,000 回のオートパイロット、2 TB ストレージ、月 25,000 回のアプリ呼び出し）を提供します。13 人以上のチームでは Business よりお得になります。",
      },
      {
        question: "オートパイロットの実行とは何ですか？",
        answer:
          "オートパイロットがスケジュールやトリガーで開始する 1 回 1 回の実行です。タスクの割り当て、チャット、エージェントへのメンションなど、自分で開始した実行はカウントされません。回数はワークスペース内で共有され、Pro・Business・Scale では 1,000 回 $10 で追加できます。",
      },
      {
        question: "ゲストとは誰ですか？",
        answer:
          "進捗を追うだけの人です。ゲストは共有されたプロジェクトを閲覧してコメントでき、席を使いません。Business と Scale では 1 ワークスペースあたり最大 50 人まで無料で招待できます。",
      },
      {
        question: "トライアルが終わるとどうなりますか？",
        answer:
          "Business は 1 人につき 1 回、クレジットカードなしで 14 日間試せます。最初に作成したワークスペースで自動的に始まり、まだトライアルを利用していない以前からのワークスペースは「請求とプラン」から始められます。トライアル中のアプリ呼び出しとストレージには専用の枠があり、「請求とプラン」で確認できます。終了後はプランを選ぶか、Free に切り替えます。データは削除されず、設定済みの Business の機能はそのまま有効で、アップグレード後に再び変更できます。コメントのシークレットスキャンは、アップグレードするまで停止します。",
      },
      {
        question: "席はどのように請求されますか？",
        answer:
          "Pro と Business はメンバー単位の料金です。メンバーと承諾待ちの招待はそれぞれ 1 席を使い、ゲストとエージェントは使いません。期間の途中で追加した席は日割りで請求され、メンバーが抜けても次の更新まで引き続き使え、更新時には使用中の席の分だけ請求されます。Scale は定額でシート数を数えません。Scale から Business や Pro に切り替える場合は、現在のメンバー数と承諾待ち招待数でシート課金に戻ります。",
      },
      {
        question: "返金はできますか？",
        answer:
          "月払いは返金できません。解約しても、支払い済みの期間の終わりまでプランを使えます。年払いを新しく購入した場合は、購入から 14 日以内なら全額返金できます。更新分は返金できません。ダウングレードや席の削減では返金されません。ダウングレードしても支払い済みの期間の終わりまで現在のプランを使え、次回の更新から新しいプランの料金になります。削減した席は次回の更新から請求されなくなります。オートパイロットの追加実行は返金できません。当社の誤請求は全額返金します。そのほかのご相談は support@multica.ai までメールしてください。これらは消費者保護法に基づくお客様の権利を制限するものではありません。",
      },
      {
        question: "リリース特典はどう使えますか？",
        answer: "{date}までに Pro・Business・Scale のいずれかを年払いで契約すると、初年度が 30% オフになります。更新時は通常の年払い料金です。",
      },
      {
        question: "Multica はセルフホストできますか？",
        answer:
          "はい。コミュニティ版は組織内での利用なら無料です。Enterprise では SSO、監査ログ、独自のブランド、セルフホスト環境へのサポートが加わります。",
      },
    ],
  },
};
