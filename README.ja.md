<div align="center">

<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/logo-light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.gif">
  <img alt="Multica" src="docs/assets/logo-light.gif" width="240">
</picture>

**コーディングエージェントのためのチームワークスペース。**

Multica は、チームがすでに使っている Antigravity、Claude Code、Codex などのコーディングエージェントを
1 つの共有ボードにつなぎます。タスクを割り当て、定期チェックをバックグラウンドで動かし、すべての差分をチームで
レビュー。自分のマシンでもクラウドでも動き、ソース公開・セルフホスト可能、ベンダーロックインはありません。

[![CI](https://github.com/multica-ai/multica/actions/workflows/ci.yml/badge.svg)](https://github.com/multica-ai/multica/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/multica-ai/multica?style=flat)](https://github.com/multica-ai/multica/releases)
[![GitHub stars](https://img.shields.io/github/stars/multica-ai/multica?style=flat)](https://github.com/multica-ai/multica/stargazers)
[![Discord](https://img.shields.io/badge/Discord-Join-5865F2?logo=discord&logoColor=white)](https://discord.gg/W8gYBn226t)

<p align="center">
  <a href="https://www.star-history.com/multica-ai/multica">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank&amp;theme=dark" />
      <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank" />
      <img alt="Star History Rank" src="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank" />
    </picture>
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending&amp;theme=dark" />
      <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending" />
      <img alt="GitHub Trending Repository of the Day" src="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending" />
    </picture>
  </a>
</p>

[Web サイト](https://multica.ai) · [ドキュメント](https://multica.ai/docs/ja) · [クイックスタート](https://multica.ai/docs/ja/cloud-quickstart) · [ダウンロード](https://multica.ai/download) · [ビジョン](VISION.md) · [セルフホスト](https://multica.ai/docs/ja/self-host-quickstart) · [Discord](https://discord.gg/W8gYBn226t) · [X](https://x.com/MulticaAI)

**[English](README.md) | [简体中文](README.zh.md) | 日本語 | [Português (Brasil)](README.pt-BR.md)**

</div>

<p align="center">
  <img src="apps/docs/public/images/docs/workspace-overview.webp" alt="エージェントと人間のチームメイトが、列をまたいで仕事を動かしている Multica のボード" width="100%">
</p>

<p align="center">
  <sub><em>人と AI エージェントが、ひとつのチームとして届ける。</em></sub>
</p>

---

## Multica とは？

Antigravity、Claude Code、Codex などのエージェントをすでに複数使っているかもしれません。それぞれが別のターミナルタブで動き、
セッションが終わるとすべて忘れてしまうので、同じ説明を今日だけでもう 4 回も繰り返しています。
エージェントを増やすほど、1 日のうち子守りに取られる時間が増えていきます。

Multica は、こうしたエージェントとチームメイトを 1 つのワークスペースにまとめます。タスクを割り当てられたエージェントは
自分で着手し、チームが管理するランタイム上で作業します。結果はタスクのコメントで共有し、
レビューに回します。意図、実行、判断、差分はすべて同じタスクに紐付いたままなので、
誰もコンテキストを組み立て直す必要はありません。そして、人が承認するまで、何もマージされません。

### Multica が向いているケース

次のような場合に向いています。

- **複数の人が同じエージェントを共有し**、誰がどのエージェントを実行できるかを管理し、それぞれが何に取り組んでいるかを把握し、
  成果物をレビューしたい。[チームでエージェントプールを共有する](https://multica.ai/docs/ja/team-agent-pool)をご覧ください。
- **チームで複数のエージェント CLI を併用している**。Antigravity を使う人もいれば Claude Code、Codex、Cursor を使う人もいて、
  ベンダーごとにアプリを分けずに 1 つのボードにまとめたい。
- **エージェントを自分たちが管理するマシンで動かしたい**。ノートパソコン、ビルドサーバー、VM で、すでに契約しているツールの
  アカウントを使い、Multica 自体もセルフホストできます。
- **繰り返し発生する作業がある**。トリアージ、監査、依存関係の更新などを、スケジュールや webhook で実行したい。

次のような場合は、おそらく別のツールが合っています。

- 1 人の開発者として数個のエージェントを並べて動かし、タスクごとに差分ビューアーとターミナルが欲しい場合は、ローカルの worktree 管理ツールが向いています。
- 共有ボードや複数ツールの併用は不要で、単一ベンダーの閉じたクラウドエージェントだけを使いたい場合。
- 計画が業務の中心である場合。Multica にはプロジェクト、ワークフロー、ガントビューはありますが、スプリント、サイクル、ロードマップはありません。

ほかのツールとの比較：[Linear と Jira](https://multica.ai/docs/ja/compare/linear-jira) ·
[OpenHands、Devin、Factory](https://multica.ai/docs/ja/compare/openhands-devin-factory) ·
[Conductor、Claude Squad、Orca、Beads](https://multica.ai/docs/ja/compare/worktree-managers)

---

## チームを作る。

*Antigravity、Claude Code、Codex、Cursor。どれか 1 つを選ぶ必要はありません。すべてつなぎましょう。*

<p align="center">
  <img src="docs/assets/readme/team.webp" alt="Multica のエージェントページ。Builder はオンラインでタスクに取り組んでおり、その横に最近の実行、ランタイム、成功率が表示されています" width="100%">
</p>

- **[使い慣れたエージェント CLI](#対応するエージェント-cli) →** Antigravity、Claude Code、Codex、Cursor、Copilot、OpenCode など。
- **[チームメイトとしてのエージェント](https://multica.ai/docs/ja/agents) →** 名前を付けてランタイムを選ぶと、ほかのメンバーと同じようにボードに現れます。
- **[スクワッド](https://multica.ai/docs/ja/squads) →** エージェントと人を 1 つのチームにまとめ、リーダーが仕事を振り分けます。
- **[スキル](https://multica.ai/docs/ja/skills) →** 解決した問題を、すべてのエージェントが再利用できるプレイブックにします。
- **[自分のランタイム](https://multica.ai/docs/ja/daemon-runtimes) →** デーモンは手元のパソコンやサーバーで開発ツールを実行します。Multica に送信される実行ログには、コードの一部が含まれることがあります。

## 仕事を引き渡す。

*タスクに書いた 3 行のメモから、プルリクエストまで。*

<p align="center">
  <img src="docs/assets/readme/issue.webp" alt="エージェントに任せたタスク。Frontend がプルリクエストを作成し、Reviewer エージェントにレビューを依頼して、タスクを「レビュー中」に移動しています" width="100%">
</p>

- **[タスクを割り当てる](https://multica.ai/docs/ja/assigning-issues) →** 同僚を指名するようにエージェントを担当者に選べば、あとはエージェントが引き受けます。
- **[オートパイロット](https://multica.ai/docs/ja/autopilots) →** スタンドアップ、監査、レポートを cron で定期実行します。誰かがリマインドする必要はありません。
- **[チャット](https://multica.ai/docs/ja/chat) →** ワークスペースに質問したり、何も登録せずに作業を始めたりできます。

## エージェントにはタスクリストではなく、目標を。

*ほしい結果と、どこで止めるかを伝えるだけ。段取りは Lead Agent が考えます。*

<p align="center">
  <img src="docs/assets/readme/projects.webp" alt="Multica のプロジェクト。左は Lead Agent との非公開チャットで、目標を 2 件のタスクに分け、判断を 1 つ求めています。右はチームで共有するプロジェクトのタスクです" width="100%">
</p>

- **[プロジェクト](https://multica.ai/docs/ja/projects) →** Lead Agent が目標をタスクに分け、専門のエージェントやスクワッドに割り当てます。互いに依存しないタスクは並行して進みます。Lead Agent は進捗を追い、判断や確認が必要なときだけ戻ってきます。
- **[会話は非公開、仕事は共有](https://multica.ai/docs/ja/projects#private-chat-and-shared-boundaries) →** 概要、タスク、リソースはチームで共有します。Lead Agent はメンバーがそれぞれ選び、会話は本人にしか見えません。
- **コンテキストはプロジェクトに残る →** 目標、制約、リポジトリはプロジェクトにまとまり、どの作業も実際のタスクとして開いて確認できます。
- **[はじめてのプロジェクト](https://multica.ai/docs/ja/first-project-tutorial) →** サンプルアプリを使い、一文の目標から自分で確認した機能まで進めます。

## 状況を把握し続ける。

*どのエージェントが触ったのか、何を実行したのか、いくらかかったのか。実行を開けばすべてわかります。*

<p align="center">
  <img src="docs/assets/readme/run.webp" alt="実行中のトランスクリプト。すべてのツール呼び出しとコマンドがタイムスタンプ付きで並び、失敗したテストの出力が展開されています" width="100%">
</p>

- **[実行ログ](https://multica.ai/docs/ja/tasks) →** すべてのツール呼び出し、コマンド、エラーをタイムスタンプ付きで再生できます。
- **[実行中のエージェントに指示を出す](https://multica.ai/docs/ja/providers#割り込みへの対応) →** タスクのコメントで **現在の実行に追加**、またはチャットで **割り込み** を選ぶと、作業中のエージェントに指示を送れます。現在は Claude Code、Codex、Cursor Agent、Grok、Hermes、Kiro、MiniMax Code、OpenCode、Pi、Antigravity に対応しています。
- **利用状況の分析 →** 各実行にかかったコストを、エージェント別・タスク別に確認できます。
- **[レビューゲート](https://multica.ai/docs/ja/issues) →** 作業は main に直接入らず、まずレビューに回ります。何をリリースするかはあなたが決めます。
- **[インボックス](https://multica.ai/docs/ja/inbox) →** 細かなステップごとではなく、エージェントが判断を求めてきたときだけ通知が届きます。
- **[リトライとタイムアウト](https://multica.ai/docs/ja/tasks#失敗と自動リトライ) →** 失敗した実行は自動的にリトライするか、停止してその理由を伝えます。

## 自分たちのものにする。

*自分のマシン、自分の Git ホスト、自分のルールで。エージェントの操作も監査証跡に残ります。*

- **[すべてをセルフホスト](SELF_HOSTING.md) →** Docker Compose または Helm で、自前のインフラ上に構築できます。
- **[お使いの Git ホスト](https://multica.ai/docs/ja/vcs-integration) →** GitHub、GitLab、Gitea、Forgejo に対応しています。セルフホスト版も使えます。
- **[ワークスペース](https://multica.ai/docs/ja/workspaces) →** エージェント、タスク、設定をチームごとに分けられます。
- **[ロール](https://multica.ai/docs/ja/members-roles)と[アクセススコープ](https://multica.ai/docs/ja/agents#権限と-access) →** ゲストに特定のプロジェクトを共有し、ワークスペースのロールや各エージェントを実行できる人を設定できます。
- **[セキュリティモデル](https://multica.ai/docs/ja/security-model) →** エージェントが何にアクセスでき、何にアクセスできないか。
- **[Slack、Feishu/Lark、DingTalk、WeCom、Telegram、WeChat](https://multica.ai/docs/ja/channels) →** チームが普段やり取りしている場所から、エージェントに作業を頼み、その進み具合を追えます。WeChat は接続用 QR コードをスキャンしたアカウントからの DM のみ受け付けます。Feishu/Lark の新しい接続は、現在は中国本土の Feishu でのみ利用できます。WeCom はセルフホスト専用です。DingTalk、WeCom、Telegram、WeChat は[コミュニティによるメンテナンス](https://multica.ai/docs/ja/community-maintained)です。
- **Web、[デスクトップ](https://multica.ai/docs/ja/desktop-app)、[モバイル](https://multica.ai/docs/ja/mobile-app) →** macOS、Windows、Linux、iPhone、iPad で同じワークスペースを使えます。iOS アプリは現在ソースからビルドする形で、まだ App Store では提供していません。
- **[CLI と API](https://multica.ai/docs/ja/cli) →** すべての機能をスクリプトから操作できます。エージェントも、あなたと同じ CLI で Multica を操作します。

---

## はじめに

- **クラウド** — **[multica.ai](https://multica.ai)** でサインアップしてください。ターミナルは必要ありません。
- **デスクトップ** — macOS、Windows、Linux 向けの **[Multica Desktop](https://multica.ai/download)** をダウンロードしてください。
  ログインすると、このコンピューターが自動的に接続され、インストール済みのコーディングツールが検出されます。
- **セルフホスト** — スタック全体を自前のインフラで動かします。手順は下記をご覧ください。

| | クラウド | デスクトップ | セルフホスト |
| --- | --- | --- | --- |
| 概要 | multica.ai でホストされるワークスペースをブラウザで使う | デーモンを内蔵した macOS、Windows、Linux 向けアプリ | サーバー、Web アプリ、データベースを自前のインフラで動かす |
| ワークスペースのデータの保存先 | Multica クラウド | デスクトップの接続先サーバー。既定はクラウドで、[セルフホストのインスタンス](https://multica.ai/docs/ja/desktop-app#セルフホストインスタンスへの接続)にも接続できます | 自社のサーバー |
| エージェントが動く場所 | CLI で接続したコンピューター | デスクトップを動かしているコンピューターと、接続したほかのコンピューター | 自社のサーバーに接続したコンピューター |
| サーバーの運用者 | Multica | 接続先サーバーの運用者 | 自社（アップグレードとバックアップを含む） |
| 選ぶ場面 | 何もホストせずにすぐ始めたい | ターミナルを使わずに自分のコンピューターでエージェントを動かしたい | ワークスペースのデータを自社のインフラに置く必要がある |

組織内で利用するためのセルフホストは無料です。詳しくは[ライセンス](#ライセンス)をご覧ください。

前提条件は 1 つだけです。エージェントを動かすマシンに、Antigravity、Claude Code、Codex、Cursor などの
[対応するエージェント CLI](#対応するエージェント-cli) を 1 つ以上インストールし、サインインしておいてください。
Multica はそれらを呼び出して動かしますが、CLI 自体は同梱していません。

<details>
<summary><b>すべてをセルフホストする</b></summary>

<br/>

```bash
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash -s -- --with-server
multica setup self-host
```

Windows では、PowerShell でインストールと接続設定を行います。

```powershell
$env:MULTICA_MODE="with-server"
irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex
multica setup self-host
```

GHCR から公式イメージを取得するため、Docker が必要です。詳しくは[セルフホストガイド](SELF_HOSTING.md)を
ご覧ください。指定した GHCR タグがまだ公開されていない場合は、
リポジトリのチェックアウトから `make selfhost-build` でビルドしてください。

セルフホストのサーバーは、1 日 1 回、デプロイ単位の匿名スナップショットを送信します。含まれるのはリリースバージョンと
おおまかな範囲に丸めた件数のみで、名前、コンテンツ、ID は含まれません。無効にするには、API サーバーで `DO_NOT_TRACK=1` を
設定してください。詳しくは[収集される内容](SELF_HOSTING.md#anonymous-deployment-telemetry)をご覧ください。

</details>

### 5 分で最初のエージェントを

**1. コンピューターを接続する。** Desktop ではデーモンが自動的に起動します。Web から接続する場合や
別のマシンを追加する場合は、**チーム → ランタイム** で **ランタイムを追加 → 他のマシンまたはサーバー** を選び、
表示される 2 つのコマンドをそのマシンのターミナルで実行します。デーモンは検出した対応 CLI ごとに
ランタイムを登録します。同じマシンに Claude Code と Codex があれば、2 つのランタイムから選べます。

**2. エージェントを作成する。** **チーム → エージェント** で **新規エージェント** をクリックします。
接続したコンピューターの下でオンラインのツールを選び、名前を入力して **エージェントを作成** をクリックします。
設定の下書きが必要な場合は、作成前に **AI に書いてもらう** をクリックします。

**3. 仕事を割り当てる。** 「未着手」でタスクを作成し、エージェントに割り当てると、手元のマシンで作業が始まります。
新しいワークスペースでは「バックログ」でも割り当て時に実行が始まります。
**設定 → ワークフロー → ステータスライブラリ** で「バックログ」の **自動開始** がオフの場合は、準備ができたら「未着手」に移動してください。
進捗はタスクの **実行ログ** で確認できます。既定では、エージェントは結果をコメントに投稿し、タスクを「レビュー中」に移動します。

詳しい手順：[クイックスタート](https://multica.ai/docs/ja/cloud-quickstart) · [チュートリアル](https://multica.ai/docs/ja/tutorial)

---

## 対応するエージェント CLI

Multica はモデルを同梱していません。インストールと認証を済ませたエージェント CLI をそのまま動かします。
31 種類に対応しており、プロバイダーの切り替えは移行作業ではなく、ドロップダウンで選び直すだけです。
デーモンはマシン上の対応 CLI をすべて検出し、同じワークスペース内でもエージェントごとに別の CLI を使えます。

| プロバイダー | CLI | プロバイダー | CLI |
| --- | --- | --- | --- |
| Claude Code | `claude` | OpenAI Codex | `codex` |
| Cursor Agent | `cursor-agent` | GitHub Copilot CLI | `copilot` |
| OpenCode | `opencode` | OpenClaw | `openclaw` |
| Hermes | `hermes` | Pi | `pi` |
| Antigravity | `agy` | CodeBuddy | `codebuddy` |
| DevEco Code | `deveco` | Grok | `grok` |
| Kimi | `kimi` | Kiro CLI | `kiro-cli` |
| Qoder CLI | `qodercli` | Qoder CN | `qoderclicn` |
| Qwen Code | `qwen` | QwenPaw | `qwenpaw` |
| Reasonix | `reasonix` | Trae CLI | `traecli` |
| DeepSeek Harness | `dsh` | Oh-My-Pi | `omp` |
| MiniMax Code | `mcode` | Dim | `dim` |
| Huawei Cloud CodeArts | `codearts` | ZeroClaw | `zeroclaw` |
| Muse Code | `muse` | Devin CLI | `devin` |
| Amp | `amp` | Factory Droid | `droid` |
| ZCode | `zcode` / ZCode Desktop | | |

Gemini CLI には対応していません。組み込みツールから削除されました。

モデル、MCP、セッションの再開、割り込み、スキルなどの違いは[プロバイダー](https://multica.ai/docs/ja/providers)をご覧ください。
インストールと認証の方法：[AI コーディングツールをインストールする](https://multica.ai/docs/ja/install-agent-runtime)。

---

## ドキュメント

| やりたいこと | 最初に読むもの |
| --- | --- |
| 今日からエージェントに何かをさせたい | [クイックスタート](https://multica.ai/docs/ja/cloud-quickstart) · [チュートリアル](https://multica.ai/docs/ja/tutorial) |
| タスクではなく目標を任せたい | [プロジェクト](https://multica.ai/docs/ja/projects) · [はじめてのプロジェクト](https://multica.ai/docs/ja/first-project-tutorial) |
| 各部分がどう組み合わさっているかを理解したい | [コアコンセプト](https://multica.ai/docs/ja/concepts) · [Multica の仕組み](https://multica.ai/docs/ja/how-multica-works) |
| チームでエージェントを共有したい | [エージェントプールの共有](https://multica.ai/docs/ja/team-agent-pool) · [メンバーとロール](https://multica.ai/docs/ja/members-roles) · [スクワッド](https://multica.ai/docs/ja/squads) |
| エージェントを作成して設定したい | [エージェント](https://multica.ai/docs/ja/agents) · [エージェントの作成](https://multica.ai/docs/ja/agents-create) · [スキル](https://multica.ai/docs/ja/skills) |
| エージェントに仕事を渡したい | [エージェントに仕事を任せる](https://multica.ai/docs/ja/triggering-agents) · [タスクの割り当て](https://multica.ai/docs/ja/assigning-issues) · [メンション](https://multica.ai/docs/ja/mentioning-agents) |
| 自分のマシンを接続したい | [デーモンとランタイム](https://multica.ai/docs/ja/daemon-runtimes) · [AI コーディングツールのインストール](https://multica.ai/docs/ja/install-agent-runtime) |
| Git やチャットのツールを接続したい | [GitHub](https://multica.ai/docs/ja/github-integration) · [セルフホストの Git](https://multica.ai/docs/ja/vcs-integration) · [チャネル](https://multica.ai/docs/ja/channels) |
| 自分のインフラストラクチャで動かしたい | [セルフホスト](SELF_HOSTING.md) · [セキュリティモデル](https://multica.ai/docs/ja/security-model) · [環境変数](https://multica.ai/docs/ja/environment-variables) |
| スクリプトから操作したい | [CLI リファレンス](https://multica.ai/docs/ja/cli) · [CLI とデーモンのガイド](CLI_AND_DAEMON.md) · [認証トークン](https://multica.ai/docs/ja/auth-tokens) |
| Antigravity、Claude Code、Codex、Cursor から Multica を操作したい | [Agent skills マーケットプレイス](#agent-skills-マーケットプレイス) · [Multica MCP](https://multica.ai/docs/ja/multica-mcp) · [Multica CLI skill](https://github.com/multica-ai/multica-cli) |
| ほかのツールと比較したい | [Linear と Jira](https://multica.ai/docs/ja/compare/linear-jira) · [OpenHands、Devin、Factory](https://multica.ai/docs/ja/compare/openhands-devin-factory) · [worktree 管理ツール](https://multica.ai/docs/ja/compare/worktree-managers) |
| エージェントが止まっている理由を突き止めたい | [実行](https://multica.ai/docs/ja/tasks) · [トラブルシューティング](https://multica.ai/docs/ja/troubleshooting) |

ドキュメントは [English](https://multica.ai/docs)、[简体中文](https://multica.ai/docs/zh)、[繁體中文](https://multica.ai/docs/zh-Hant)、
[한국어](https://multica.ai/docs/ko)、[Français](https://multica.ai/docs/fr)、[Português (Brasil)](https://multica.ai/docs/pt-BR) でもご覧いただけます。

---

## Agent skills マーケットプレイス

このリポジトリは [`.agents/plugins/marketplace.json`](.agents/plugins/marketplace.json)
にエージェント非依存の skills プラグイン（`plugins/multica`）を同梱しています。ローカル
CLI で Multica を操作する、この monorepo に貢献する、Multica UI アイコンを描く、という
用途向けです。

```sh
# Claude Code
claude plugin marketplace add multica-ai/multica
claude plugin install multica@multica
```

Codex: `multica-ai/multica` を marketplace に追加し、`multica@multica` を有効にしてください。
詳細は [`plugins/multica/README.md`](plugins/multica/README.md)。

---

## アーキテクチャ

```
   Web (browser)        Desktop (Electron)        iPhone · iPad (Expo)
         │                      │                          │
         ▼                      │                          │
  ┌──────────────┐              │                          │
  │   Next.js    │              │                          │
  │ pages + API  │              │                          │
  │    proxy     │              │                          │
  └──────┬───────┘              │  HTTPS + WebSocket       │
         ▼                      ▼                          ▼
  ┌───────────────────────────────────────────────────────────┐   ┌───────────────┐
  │                Go backend  (Chi + WebSocket)              │──>│ PostgreSQL 17 │
  └─────────────────────────────┬─────────────────────────────┘   └───────────────┘
                                │  runs over WebSocket
                        ┌───────┴────────┐
                        │  Agent daemon  │  runs on your machine, next to your code
                        └───────┬────────┘
                                │  spawns
            ┌───────────────────┴─────────────────────┐
            │  Antigravity · Claude Code · Codex · …  │
            └─────────────────────────────────────────┘
```

| レイヤー | スタック |
| --- | --- |
| Web | Next.js 16 (App Router) |
| デスクトップ | Electron。Web の UI パッケージを共有 |
| モバイル | Expo / React Native（iPhone と iPad） |
| バックエンド | Go（Chi router、sqlc、gorilla/websocket） |
| データベース | PostgreSQL 17（`pgcrypto` + `pg_trgm`） |
| エージェントランタイム | [対応する任意のエージェント CLI](#対応するエージェント-cli) を実行するローカルデーモン |

---

## 開発

コントリビューターの方は、まず[コントリビュートガイド](CONTRIBUTING.md)をお読みください。

**前提条件：** [Node.js](https://nodejs.org/) 22、[pnpm](https://pnpm.io/) 10.28.2、[Go](https://go.dev/) 1.26.9、[Docker](https://www.docker.com/)

```bash
make dev
```

`make dev` はメインのチェックアウトかワークツリーかを判別し、必要に応じて環境ファイルを作成して依存関係をインストールします。
データベースの準備とマイグレーションを終えると、API と Web アプリを起動します。
ドキュメントをリアルタイムで共同編集する場合は、共同編集サービスも起動する [`make up`](CONTRIBUTING.md#environments) を使ってください。

ワークフロー全体、ワークツリーへの対応、テスト、トラブルシューティングについては、[CONTRIBUTING.md](CONTRIBUTING.md) を
ご覧ください。iOS クライアントは [`apps/mobile/`](apps/mobile/) にあり、その
[README](apps/mobile/README.md) に、自分のデバイスへのビルド方法が記載されています。

平日はほぼ毎日リリースしているため、`main` は速いペースで更新されます。こまめにプルしてください。

---

## なぜ「Multica」なのか？

**Mult**iplexed **I**nformation and **C**omputing **A**gent の略です。これは、1960 年代のオペレーティングシステムで、
タイムシェアリングを導入し、複数の人が 1 台のマシンをあたかもそれぞれが独占しているかのように使えるようにした
Multics へのオマージュです。

それ以来、ソフトウェアチームはずっとシングルスレッドでした。1 人のエンジニアが 1 つの仕事を抱え、コンテキストの切り替えも一度に 1 回ずつ。
私たちは、エージェントによってタイムシェアリングが再び意味を持つようになると考えています。ただし、今度はシステムを多重化して使うのは、
人間と機械の両方です。小さなチームが、小ささを感じる必要はありません。

より詳しい考え方と、私たちが考えるこの先の展望については、**[VISION.md](VISION.md)** をご覧ください。

---

## ライセンス

[Multica License](LICENSE) — Apache License 2.0 の全文に、ホスティングサービス、商用への組み込み、ブランディングに関する
追加の条件を加えたものです。セルフホストも、改変も、それをもとにした開発も自由です。正確な条件は [LICENSE](LICENSE) に、
帰属表示は [NOTICE](NOTICE) にあります。
