import type { LandingDict } from "./types";
import { jaDemoCopy } from "./demo-ja";

export const jaSiteCopy: Pick<LandingDict, "site" | "home" | "demo" | "meta"> = {
  demo: jaDemoCopy,
  meta: {
    home: {
      title: "Multica — コーディングエージェントのためのチームワークスペース",
      description:
        "コーディングエージェントのためのチームワークスペース。Antigravity、Claude Code、Codex などを 1 つの共有ボードにつなぎ、定期的な開発作業とレビューをチームで進めます。",
      ogTitle: "Multica — コーディングエージェントのためのチームワークスペース",
      ogDescription: "チームと使い慣れたコーディングエージェントのための共有ボード。クラウドでもセルフホストでも。",
    },
    about: {
      title: "会社概要",
      description:
        "Multica（Multiplexed Information and Computing Agent）について。ソース公開の、コーディングエージェントのためのチームワークスペースです。",
      ogTitle: "Multica について",
      ogDescription: "Multica が生まれた経緯と、コーディングエージェントのためのチームワークスペースをつくる理由。",
    },
    changelog: {
      title: "変更履歴",
      description: "Multica の最新情報。新機能、改善、修正をまとめています。",
      ogTitle: "変更履歴 | Multica",
      ogDescription: "Multica の最新のアップデートとリリース。",
    },
    contactSales: {
      title: "営業に問い合わせる",
      description: "開発チームとコーディングエージェントをひとつのワークスペースにまとめる導入について、Multica チームにご相談ください。",
      ogTitle: "営業に問い合わせる — Multica",
      ogDescription: "チームについて教えてください。3 営業日以内にご返信します。",
    },
    download: {
      title: "Multica をダウンロード",
      description: "macOS、Windows、Linux 版の Multica をダウンロード。サーバーやリモート開発環境には CLI をインストールできます。",
      ogTitle: "Multica をダウンロード",
      ogDescription: "デーモン同梱の Multica デスクトップアプリを入手するか、サーバーやリモート開発環境に CLI をインストールしましょう。",
    },
    licensing: {
      title: "ライセンス",
      description: "Multica を無料で使える場合と商用ライセンスが必要な場合を、よくあるケースで説明します。",
      ogTitle: "ライセンス — Multica",
      ogDescription: "組織内でのセルフホストは無料です。Multica をホスティングサービスとして他者に提供するには商用ライセンスが必要です。",
    },
    pricing: {
      title: "料金",
      description: "小さなチームは無料。Pro と Business はメンバー単位、Scale は人数無制限の定額プラン、Enterprise はセキュリティとセルフホスト向け。エージェントはどのプランでも無制限です。",
      ogTitle: "料金 — Multica",
      ogDescription: "支払うのはチームの人数分。エージェントは使い放題。",
    },
    privacy: {
      title: "プライバシーポリシー",
      description: "Multica が multica.ai と Multica Cloud で個人情報をどのように収集、利用、保護するか。",
      ogTitle: "プライバシーポリシー — Multica",
      ogDescription: "Multica が個人情報をどのように収集、利用、保護するか。",
    },
    terms: {
      title: "利用規約",
      description: "multica.ai でホストされている Multica サービスの利用に適用される規約。",
      ogTitle: "利用規約 — Multica",
      ogDescription: "ホスト型の Multica サービスの利用に適用される規約。",
    },
  },
  site: {
    nav: {
      product: "プロダクト",
      solutions: "ソリューション",
      resources: "リソース",
      customers: "導入事例",
      pricing: "料金",
      documentation: "ドキュメント",
      changelog: "変更履歴",
      useCases: "ユースケース",
      blog: "ブログ",
      download: "ダウンロード",
      company: "会社",
      about: "会社概要",
      careers: "採用情報",
      press: "プレス・ブランド",
      contactSales: "営業に問い合わせる",
      trust: "トラスト",
      security: "セキュリティ",
      licensing: "ライセンス",
      privacy: "プライバシー",
      terms: "利用規約",
    },
    header: {
      home: "Multica ホーム",
      navigation: "メインナビゲーション",
      docs: "ドキュメント",
      menu: "メニュー",
      githubStars: "GitHub、スター {count}",
      logIn: "ログイン",
      getStarted: "始める",
      dashboard: "ダッシュボード",
    },
    footer: {
      tagline: "コーディングエージェントのためのチームワークスペース。",
      navigation: "フッター",
      language: "言語",
      copyright: "© {year} Multica. All rights reserved.",
      starTurns: "みんなでこの星を {count} 回転させました",
    },
    localeSuggestion: {
      message: "Multica は日本語でもご覧いただけます。",
      action: "日本語で表示",
      dismiss: "閉じる",
    },
    cta: {
      title: "最初のエージェントを、今日から動かそう",
      lead: "いま使っているエージェントをつないで、最初のタスクを任せてみましょう。",
      getStarted: "始める",
      bookDemo: "デモを予約",
    },
  },
  home: {
    hero: {
      headline: "コーディングエージェントのためのチームワークスペース。",
      lead: "Antigravity、Claude Code、Codex などを 1 つの共有ボードに接続。バグ修正、PR レビュー、定期チェックをバックグラウンドで実行し、すべての結果をチームでレビューします。",
      download: "ダウンロード",
      downloadFor: "{os} 版をダウンロード",
      alsoFor: "ほかのバージョン: {platforms}",
      bookDemo: "デモを予約",
      workflowGroup: "ワークフロー",
      workflows: {
        ship: {
          label: "機能をリリース",
          short: "リリース",
          description:
            "ワークフローで動く Multica のプロジェクトボード。タスクが仕様、実装、コードレビュー、承認、リリース済みと進み、計画エージェント、コーディングエージェント、レビューエージェント、チームメンバーへ順に引き継がれます",
        },
        triage: {
          label: "バグの仕分けと修正",
          short: "バグ修正",
          description:
            "ワークフローで動くバグ対応ボード。オートパイロットが報告を受付に登録し、タスクが再現、修正、返信、解決済みと進み、トリアージエージェント、QA エージェント、コーディングエージェントへ順に引き継がれます",
        },
        checks: {
          label: "夜間チェック",
          short: "定期チェック",
          description:
            "オートパイロットで動く定期チェックボード。夜間に検出された不具合が調査、修正、レビュー、マージ済みへと進み、朝にチームメンバーが PR を承認します",
        },
      },
    },
    logoWall: { title: "これらの企業や大学の人たちが Multica を利用中" },
    features: {
      title: "コーディングエージェントで開発するチームのために",
      items: {
        runtimes: {
          title: "チームのマシンやサーバーをそのまま接続",
          body: "コマンドひとつでノート PC やチームサーバーをつなぐと、Antigravity、Claude Code、Codex などのツールを自動検出。マネージドなクラウドサンドボックスも近日公開予定です。",
          alt: "ランタイムのページ。2 台のチームマシンと自動検出されたコーディングツール、近日公開の Multica Cloud が並んでいる",
        },
        workflows: {
          title: "ワークフローが、すべてのステップを引き継ぐ",
          body: "ステータスごとに担当を決めておけば、タスクを次のステップに進めるだけで、そのステップのエージェントやメンバーに渡ります。",
          alt: "「機能をリリース」ワークフロー。仕様は Lead Agent、実装は Backend Agent、コードレビューは QA Agent、承認は Mia Chen に渡り、最後にリリース済み。実装ステップの引き継ぎ設定が開いている",
        },
        chat: {
          title: "チャットでエージェントにメンション",
          body: "Slack、Lark、DingTalk、WeCom、WeChat、Telegram から。エージェントがスレッドを読み、タスクを作って作業を始めます。",
          alt: "チームのチャットチャンネル。Mia がエクスポートの失敗について Backend Agent にメンションし、エージェントが作成して対応中の Multica タスクへのリンク付きで返信している",
        },
        autopilots: {
          title: "オートパイロットがバックグラウンドで定期チェック",
          body: "エラーの仕分け、不安定なテスト、依存関係の更新をスケジュールどおりに実行。ノート PC を閉じている間も進み、朝にチームでレビューできます。",
          alt: "オートパイロットの一覧。5 つの定期ジョブと、それぞれのエージェントと次回の実行時刻",
        },
        skills: {
          title: "チーム全員で共有するスキル",
          body: "チームのやり方を一度書いておけば、どのエージェントもそのとおりに動きます。",
          alt: "スキルの一覧。チームが書いた 5 つのスキルと、それを使うエージェント",
        },
      },
    },
    agents: {
      lead: "新しいエージェントを覚える必要はありません。",
      title: "いま使っているものを、そのまま。",
      all: "全 31 種のエージェント",
    },
    updates: {
      eyebrow: "変更履歴",
      title: "最近のリリース。",
      latest: "最新",
      more: "ほか {count} 件",
      all: "すべてのリリース",
    },
  },
};
