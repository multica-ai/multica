<div align="center">

<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/logo-light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.gif">
  <img alt="Multica" src="docs/assets/logo-light.gif" width="240">
</picture>

**Командное рабочее пространство для ваших ИИ-агентов разработки.**

Multica объединяет Antigravity, Claude Code, Codex и другие инструменты разработки с ИИ, которыми уже пользуется ваша команда, на одной общей доске. Назначайте задачи, запускайте регулярные фоновые проверки и вместе просматривайте каждое изменение — на своих компьютерах или в облаке. Исходный код доступен, систему можно развернуть самостоятельно, привязки к одному поставщику нет.

[![CI](https://github.com/multica-ai/multica/actions/workflows/ci.yml/badge.svg)](https://github.com/multica-ai/multica/actions/workflows/ci.yml)
[![Релиз](https://img.shields.io/github/v/release/multica-ai/multica?style=flat)](https://github.com/multica-ai/multica/releases)
[![Звёзды GitHub](https://img.shields.io/github/stars/multica-ai/multica?style=flat)](https://github.com/multica-ai/multica/stargazers)
[![Discord](https://img.shields.io/badge/Discord-Join-5865F2?logo=discord&logoColor=white)](https://discord.gg/W8gYBn226t)

<p align="center">
  <a href="https://www.star-history.com/multica-ai/multica">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank&amp;theme=dark" />
      <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank" />
      <img alt="Рейтинг Star History" src="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank" />
    </picture>
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending&amp;theme=dark" />
      <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending" />
      <img alt="Популярный репозиторий дня на GitHub" src="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending" />
    </picture>
  </a>
</p>

[Сайт](https://multica.ai) · [Документация](https://multica.ai/docs/ru) · [Быстрый старт](https://multica.ai/docs/ru/cloud-quickstart) · [Скачать](https://multica.ai/download) · [Наше видение](VISION.ru.md) · [Свой сервер](SELF_HOSTING.ru.md) · [Discord](https://discord.gg/W8gYBn226t) · [X](https://x.com/MulticaAI)

**[English](README.md) | [简体中文](README.zh.md) | [日本語](README.ja.md) | [Português (Brasil)](README.pt-BR.md) | Русский**

</div>

<p align="center">
  <img src="apps/docs/public/images/docs/workspace-overview.webp" alt="Доска Multica: агенты и люди вместе перемещают задачи между колонками" width="100%">
</p>

<p align="center">
  <sub><em>Люди и ИИ-агенты выпускают изменения одной командой.</em></sub>
</p>

---

<a id="what-is-multica"></a>

## Что такое Multica?

Вы уже работаете с Antigravity, Claude Code, Codex и другими агентами разработки. Каждый живёт в своей вкладке терминала, теряет контекст после завершения сеанса и заставляет вас снова объяснять одно и то же. Чем больше агентов, тем больше времени уходит на координацию.

Multica собирает агентов и ваших коллег в одном рабочем пространстве. Агент получает задачу, самостоятельно берётся за неё, работает в подконтрольной вам среде выполнения, сообщает о ходе работы в комментариях и передаёт результат на проверку. Замысел, запуск, решения и изменения кода остаются связаны с одной задачей. Команде не приходится восстанавливать контекст, а выпуск изменений требует решения человека.

<a id="when-to-use-multica"></a>

### Когда подходит Multica

Multica полезна, если:

- **Несколько человек используют общих агентов** и хотят управлять доступом к запуску, видеть текущую работу и проверять результаты. См. [Общий пул агентов для команды](https://multica.ai/docs/ru/team-agent-pool).
- **Команда использует разные CLI агентов** — например, Antigravity, Claude Code, Codex или Cursor — и хочет одну доску вместо отдельного приложения для каждого поставщика.
- **Агенты должны работать на ваших машинах** — ноутбуках, сборочных серверах или виртуальных машинах — с уже оплаченными учётными записями инструментов. Саму Multica также можно развернуть у себя.
- **Работа повторяется** — разбор входящих задач, аудиты, обновления зависимостей — и должна запускаться по расписанию или вебхуку.

Multica может не подойти, если:

- Вы работаете один, запускаете несколько агентов параллельно и прежде всего хотите просмотр изменений и отдельный терминал на задачу. Для этого лучше подойдёт локальный менеджер рабочих деревьев Git.
- Вам нужен закрытый облачный агент одного поставщика без общей командной доски и нескольких инструментов разработки.
- В центре вашего процесса находится планирование. В Multica есть проекты, рабочие процессы и диаграммы Ганта, но нет спринтов, циклов и дорожных карт.

Сравнения: [Linear и Jira](https://multica.ai/docs/ru/compare/linear-jira) · [OpenHands, Devin и Factory](https://multica.ai/docs/ru/compare/openhands-devin-factory) · [Conductor, Claude Squad, Orca и Beads](https://multica.ai/docs/ru/compare/worktree-managers).

---

<a id="build-the-team"></a>

## Соберите команду

*Antigravity, Claude Code, Codex, Cursor — не обязательно выбирать один инструмент. Подключите все.*

<p align="center">
  <img src="docs/assets/readme/team.webp" alt="Страница агента в Multica: Builder онлайн и работает над задачей; рядом видны последние запуски, среда выполнения и доля успешных запусков" width="100%">
</p>

- **[Уже знакомые вам CLI агентов](#поддерживаемые-cli-агентов-31) →** Antigravity, Claude Code, Codex, Cursor, Copilot, OpenCode и другие.
- **[Агенты как коллеги](https://multica.ai/docs/ru/agents) →** Задайте каждому имя, провайдера и среду выполнения. На доске они появляются наравне с другими участниками.
- **[Команды агентов](https://multica.ai/docs/ru/squads) →** Объединяйте агентов и людей в команду; руководитель распределяет работу.
- **[Навыки](https://multica.ai/docs/ru/skills) →** Превращайте решённые задачи в инструкции, которые могут использовать разные агенты.
- **[Своя среда выполнения](https://multica.ai/docs/ru/daemon-runtimes) →** Агент работает на вашей машине: демон запущен на ноутбуке или облачном сервере. Код остаётся на этой машине.

<a id="hand-off-the-work"></a>

## Передавайте работу

*Всё начинается с нескольких предложений в задаче и заканчивается pull request.*

<p align="center">
  <img src="docs/assets/readme/issue.webp" alt="Задача, переданная агенту: Frontend открыл pull request, запросил проверку у агента Reviewer и перевёл задачу на ревью" width="100%">
</p>

- **[Назначьте задачу](https://multica.ai/docs/ru/assigning-issues) →** Выберите агенту роль исполнителя, как выбрали бы коллегу. Дальше он берётся за работу.
- **[Автопилоты](https://multica.ai/docs/ru/autopilots) →** Запускайте регулярные отчёты, аудиты и стендапы по cron без напоминаний.
- **[Чат](https://multica.ai/docs/ru/chat) →** Задайте вопрос рабочему пространству или начните работу без создания задачи.
- **[Проекты](https://multica.ai/docs/ru/projects) →** Группируйте задачи и прикрепляйте репозитории и документы, которые нужны агентам как контекст.

<a id="stay-in-the-loop"></a>

## Следите за результатом

*Какой агент внёс изменение? Что он запускал? Сколько это стоило? Откройте запуск.*

<p align="center">
  <img src="docs/assets/readme/run.webp" alt="Журнал текущего запуска: вызовы инструментов и команды с отметками времени; открыт вывод упавшего теста" width="100%">
</p>

- **[Журнал выполнения](https://multica.ai/docs/ru/tasks) →** Просматривайте вызовы инструментов, команды и ошибки с отметками времени.
- **[Управление работающим агентом](https://multica.ai/docs/ru/providers#steer-a-running-run) →** Ответьте во время работы, и сообщение попадёт в текущий запуск. Сейчас это поддерживают Claude Code, Codex, Cursor Agent, Grok, Hermes, Kiro, MiniMax Code, Pi и Antigravity.
- **Аналитика использования →** Смотрите стоимость каждого запуска с разбивкой по агентам и задачам.
- **[Проверка результатов](https://multica.ai/docs/ru/issues) →** Работа поступает на ревью. Решение о выпуске принимаете вы.
- **[Входящие](https://multica.ai/docs/ru/inbox) →** Получайте уведомления, когда агенту нужно ваше решение, а не о каждом шаге.
- **[Повторы и тайм-ауты](https://multica.ai/docs/ru/tasks#failures-and-automatic-retries) →** Неудачные запуски повторяются автоматически либо останавливаются с объяснением причины.

<a id="make-it-yours"></a>

## Настройте под себя

*Ваши компьютеры, ваш Git-сервер и ваши правила. Действия агентов тоже попадают в журнал.*

- **[Развёртывание у себя](SELF_HOSTING.ru.md) →** Docker Compose или Helm в вашей инфраструктуре.
- **[Ваш Git-сервер](https://multica.ai/docs/ru/vcs-integration) →** GitHub, GitLab, Gitea или Forgejo, включая самостоятельно размещённые серверы.
- **[Рабочие пространства](https://multica.ai/docs/ru/workspaces) →** Отдельные агенты, задачи и настройки для каждой команды.
- **[Роли](https://multica.ai/docs/ru/members-roles) и [права доступа](https://multica.ai/docs/ru/agents#permissions-and-access) →** Открывайте гостям выбранные проекты, управляйте ролями участников и определяйте, кто может запускать каждого агента.
- **[Модель безопасности](https://multica.ai/docs/ru/security-model) →** К каким данным и ресурсам агент получает доступ.
- **[Slack, Feishu/Lark, DingTalk, WeCom, Telegram и WeChat](https://multica.ai/docs/ru/channels) →** Запускайте агентов и следите за работой там, где уже общается команда. В WeChat личные сообщения принимаются только от аккаунта, который отсканировал QR-код подключения. Новые подключения Feishu/Lark пока доступны только для Feishu в материковом Китае. Интеграции DingTalk, WeCom, Telegram и WeChat [поддерживаются сообществом](https://multica.ai/docs/ru/community-maintained).
- **Веб-версия, [приложение для компьютера](https://multica.ai/docs/ru/desktop-app) и [мобильное приложение](https://multica.ai/docs/ru/mobile-app) →** Одно рабочее пространство на macOS, Windows, Linux, iPhone и iPad. Сейчас приложение для iOS можно собрать из исходников; в App Store его пока нет.
- **[CLI и API](https://multica.ai/docs/ru/cli) →** Работой можно управлять из скриптов. Агенты используют тот же CLI Multica, что и вы.

---

<a id="get-started"></a>

## Начало работы

- **Облако** — зарегистрируйтесь на **[multica.ai](https://multica.ai)**. Терминал не нужен.
- **Приложение для компьютера** — скачайте **[Multica Desktop](https://multica.ai/download)** для macOS, Windows или Linux. Оно автоматически подключит компьютер как среду выполнения.
- **Свой сервер** — разверните весь стек в своей инфраструктуре по инструкции ниже.

| | Облако | Приложение для компьютера | Свой сервер |
| --- | --- | --- | --- |
| Что это | Рабочее пространство на multica.ai, доступное в браузере | Приложение для macOS, Windows и Linux со встроенным демоном | Сервер, веб-приложение и база данных в вашей инфраструктуре |
| Где хранятся данные | В Multica Cloud | На сервере, к которому подключено приложение: по умолчанию в облаке либо на [вашем сервере](https://multica.ai/docs/ru/desktop-app#connecting-to-a-self-hosted-instance) | На ваших серверах |
| Где работают агенты | На компьютерах, подключённых через CLI | На компьютере с приложением и других подключённых машинах | На компьютерах, подключённых к вашему серверу |
| Кто обслуживает сервер | Multica | Владелец сервера, к которому подключено приложение | Вы, включая обновления и резервное копирование |
| Когда выбирать | Хотите начать без обслуживания сервера | Хотите запускать агентов на своём компьютере без терминала | Данные рабочего пространства должны оставаться в вашей инфраструктуре |

Самостоятельное развёртывание для использования внутри своей организации бесплатно в рамках [лицензии](#лицензия).

Обязательное условие: на машине, где будут работать агенты, должен быть установлен хотя бы один [поддерживаемый CLI агента](#поддерживаемые-cli-агентов-31) с выполненным входом в учётную запись — Antigravity, Claude Code, Codex, Cursor или другой. Multica управляет этими инструментами, но не включает их в поставку.

<details>
<summary><b>Развёртывание всего стека на своём сервере</b></summary>

<br/>

```bash
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash -s -- --with-server
multica setup self-host
```

В Windows выполните оба шага в PowerShell.

```powershell
$env:MULTICA_MODE="with-server"
irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex
multica setup self-host
```

Для этого способа нужен Docker: установщик загружает официальные образы из GHCR. См. [руководство по самостоятельному развёртыванию](SELF_HOSTING.ru.md). Если выбранный тег ещё не опубликован в GHCR, используйте `make selfhost-build` из клонированного репозитория.

Свой сервер раз в день отправляет один анонимный снимок уровня развёртывания: версию релиза и сгруппированные счётчики без имён, содержимого и идентификаторов. Чтобы отключить отправку, задайте `DO_NOT_TRACK=1` на API-сервере. См. [состав телеметрии](SELF_HOSTING.ru.md#anonymous-deployment-telemetry).

</details>

<a id="your-first-agent-in-five-minutes"></a>

### Первый агент за пять минут

**1. Подключите компьютер.** *Среда выполнения (runtime)* — компьютер, на котором могут работать агенты: ноутбук или облачный сервер. Desktop автоматически регистрирует свой компьютер и обнаруживает установленные CLI агентов. В веб-версии или для подключения другой машины откройте **Команда → Среды выполнения (Team → Runtimes)**, выберите **Добавить среду выполнения → Другая машина или сервер (Add runtime → Other machine or server)** и вставьте две показанные команды в терминал на этой машине.

**2. Создайте агента.** Откройте **Команда (Team)** в боковой панели и нажмите **+** — **Новый агент (New agent)**. Выберите подключённую среду выполнения, провайдера и имя. Либо опишите нужного агента, чтобы **Build with AI** подготовил конфигурацию. Под этим именем агент появится на доске и в комментариях.

**3. Назначьте ему работу.** Создайте задачу в статусе **К выполнению** и назначьте агента, чтобы запустить работу на вашем компьютере. Назначение задачи в **Бэклоге** не запускает выполнение. Когда будете готовы, переведите её в **К выполнению**. Агент пишет о ходе работы в комментариях и после завершения переводит задачу в **На проверке**.

Подробные инструкции: [Быстрый старт](https://multica.ai/docs/ru/cloud-quickstart) · [Учебный пример](https://multica.ai/docs/ru/tutorial).

---

<a id="supported-agent-clis-31"></a>

## Поддерживаемые CLI агентов (31)

Multica не включает модель. Она управляет CLI агентов, которые уже установлены на ваших машинах и в которых выполнен вход. Поддерживается 31 инструмент. Разные агенты одного рабочего пространства могут использовать разные CLI, а сменить провайдера можно в выпадающем списке. Демон обнаруживает все поддерживаемые CLI на подключённой машине.

| Провайдер | CLI | Провайдер | CLI |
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

Gemini CLI не поддерживается: он удалён из списка встроенных инструментов.

Различия между инструментами — модели, MCP, восстановление сеанса, сообщения во время работы и навыки — описаны на странице [Поддерживаемые инструменты разработки с ИИ](https://multica.ai/docs/ru/providers). Установка и вход: [Установка среды выполнения агента](https://multica.ai/docs/ru/install-agent-runtime).

---

<a id="documentation"></a>

## Документация

| Что я хочу сделать | С чего начать |
| --- | --- |
| Запустить первого агента сегодня | [Быстрый старт](https://multica.ai/docs/ru/cloud-quickstart) · [Учебный пример](https://multica.ai/docs/ru/tutorial) |
| Понять устройство системы | [Основные понятия](https://multica.ai/docs/ru/concepts) · [Как работает Multica](https://multica.ai/docs/ru/how-multica-works) |
| Дать команде общий доступ к агентам | [Общий пул агентов](https://multica.ai/docs/ru/team-agent-pool) · [Участники и роли](https://multica.ai/docs/ru/members-roles) · [Команды агентов](https://multica.ai/docs/ru/squads) |
| Создать и настроить агентов | [Агенты](https://multica.ai/docs/ru/agents) · [Создание агента](https://multica.ai/docs/ru/agents-create) · [Навыки](https://multica.ai/docs/ru/skills) |
| Передать работу агенту | [Запуск агентов](https://multica.ai/docs/ru/triggering-agents) · [Назначение задач](https://multica.ai/docs/ru/assigning-issues) · [Упоминания](https://multica.ai/docs/ru/mentioning-agents) |
| Подключить свои компьютеры | [Демон и среды выполнения](https://multica.ai/docs/ru/daemon-runtimes) · [Установка среды выполнения агента](https://multica.ai/docs/ru/install-agent-runtime) |
| Подключить Git и мессенджеры | [GitHub](https://multica.ai/docs/ru/github-integration) · [Свой Git-сервер](https://multica.ai/docs/ru/vcs-integration) · [Каналы](https://multica.ai/docs/ru/channels) |
| Развернуть систему в своей инфраструктуре | [Свой сервер](SELF_HOSTING.ru.md) · [Модель безопасности](https://multica.ai/docs/ru/security-model) · [Переменные окружения](https://multica.ai/docs/ru/environment-variables) |
| Автоматизировать работу скриптами | [Справочник CLI](https://multica.ai/docs/ru/cli) · [Руководство по CLI и демону](CLI_AND_DAEMON.ru.md) · [Токены доступа](https://multica.ai/docs/ru/auth-tokens) |
| Управлять Multica из Antigravity, Claude Code, Codex или Cursor | [Multica MCP](https://multica.ai/docs/ru/multica-mcp) · [Навык Multica CLI](https://github.com/multica-ai/multica-cli) |
| Сравнить Multica с другими инструментами | [Linear и Jira](https://multica.ai/docs/ru/compare/linear-jira) · [OpenHands, Devin, Factory](https://multica.ai/docs/ru/compare/openhands-devin-factory) · [Менеджеры рабочих деревьев](https://multica.ai/docs/ru/compare/worktree-managers) |
| Разобраться, почему агент застрял | [Запуски](https://multica.ai/docs/ru/tasks) · [Устранение неполадок](https://multica.ai/docs/ru/troubleshooting) |

Документация также доступна на [английском](https://multica.ai/docs), [упрощённом китайском](https://multica.ai/docs/zh), [традиционном китайском](https://multica.ai/docs/zh-Hant), [японском](https://multica.ai/docs/ja), [корейском](https://multica.ai/docs/ko), [французском](https://multica.ai/docs/fr) и [бразильском португальском](https://multica.ai/docs/pt-BR).

---

<a id="architecture"></a>

## Архитектура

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

| Слой | Технологии |
| --- | --- |
| Веб-приложение | Next.js 16 (App Router) |
| Приложение для компьютера | Electron с общими пакетами веб-интерфейса |
| Мобильное приложение | Expo / React Native (iPhone и iPad) |
| Сервер | Go (Chi router, sqlc, gorilla/websocket) |
| База данных | PostgreSQL 17 (`pgcrypto` + `pg_trgm`) |
| Среда выполнения агента | Локальный демон, запускающий любой [поддерживаемый CLI агента](#поддерживаемые-cli-агентов-31) |

---

<a id="development"></a>

## Разработка

Начните с [руководства для контрибутеров](CONTRIBUTING.ru.md).

**Необходимые инструменты:** [Node.js](https://nodejs.org/) 22, [pnpm](https://pnpm.io/) 10.28.2, [Go](https://go.dev/) 1.26.9, [Docker](https://www.docker.com/).

```bash
make dev
```

`make dev` определяет, запущена ли команда из основного репозитория или рабочего дерева, при необходимости создаёт файл окружения и устанавливает зависимости, подготавливает базу данных, применяет миграции и запускает API и веб-приложение. Для совместного редактирования документов запускайте [`make up`](CONTRIBUTING.ru.md#environments): эта команда также поднимает сервис совместной работы.

Полный рабочий процесс, поддержка рабочих деревьев, тестирование и устранение неполадок описаны в [CONTRIBUTING.ru.md](CONTRIBUTING.ru.md). Клиент iOS находится в [`apps/mobile/`](apps/mobile/); его [README](apps/mobile/README.md) объясняет, как собрать приложение для своего устройства.

Релизы выходят почти каждый будний день, поэтому `main` быстро меняется. Регулярно подтягивайте изменения.

---

<a id="why-multica"></a>

## Почему «Multica»?

**Mult**iplexed **I**nformation and **C**omputing **A**gent — отсылка к Multics, операционной системе 1960-х годов, в которой разделение времени позволяло нескольким людям пользоваться одной машиной так, словно у каждого была своя.

Долгое время работа команд разработки оставалась однопоточной: один инженер, одна задача, одно переключение контекста за раз. Мы считаем, что агенты снова делают разделение времени актуальным. Теперь систему совместно используют люди и машины. Небольшая команда не должна чувствовать себя маленькой.

Подробное объяснение и наши дальнейшие ориентиры: **[VISION.ru.md](VISION.ru.md)**.

---

<a id="license"></a>

## Лицензия

[Лицензия Multica](LICENSE) содержит полный текст Apache License 2.0 и дополнительные условия об облачных сервисах, коммерческом встраивании и брендинге. Вы можете самостоятельно развернуть систему, изменять её и создавать решения на её основе. Точные условия приведены в [LICENSE](LICENSE), сведения об атрибуции — в [NOTICE](NOTICE).
