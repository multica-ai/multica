<a id="cli-and-agent-daemon-guide"></a>

# Руководство по CLI и демону агентов

CLI `multica` подключает локальный компьютер к Multica. Он отвечает за аутентификацию, пространства, задачи и демон, выполняющий работу ИИ локально.

<a id="installation"></a>

## Установка

### Homebrew (macOS/Linux)

```bash
brew install multica-ai/tap/multica
```

<a id="build-from-source"></a>

### Сборка из исходного кода

```bash
git clone https://github.com/multica-ai/multica.git
cd multica
make build
cp server/bin/multica /usr/local/bin/multica
```

<a id="update"></a>

### Обновление

```bash
brew upgrade multica-ai/tap/multica
```

После установки скриптом или вручную:

```bash
multica update
```

`multica update` по умолчанию использует GitHub Releases. При самостоятельном размещении можно задать совместимое зеркало метаданных и артефактов без изменения команды. Для опроса этого источника демоном явно включите самообновление: у собственного сервера оно по умолчанию выключено.

```bash
export MULTICA_RELEASE_API_BASE_URL=https://updates.example/api
export MULTICA_RELEASE_DOWNLOAD_BASE_URL=https://updates.example/releases/download
export MULTICA_DAEMON_AUTO_UPDATE=true
multica update
```

Зеркало метаданных должно обслуживать `/repos/multica-ai/multica/releases/latest` и `/repos/multica-ai/multica/releases/tags/<tag>`. Зеркало артефактов — `/<tag>/<asset-name>` с неизменным опубликованным `checksums.txt`. Без переменных сохраняются адреса GitHub.

<a id="quick-start"></a>

## Быстрый старт

```bash
# Connect to Multica Cloud
multica setup
```

Для [собственного сервера](#self-hosted-server) используйте `multica setup self-host`. Обе команды сохраняют адреса сервера и веб-приложения, выполняют вход и запускают демон. Добавьте `--remote` для входа с другого устройства.

Если оба адреса уже в профиле, а демон остановлен, вход и старт можно выполнить отдельно.

```bash
# 1. Authenticate (opens browser for login)
multica login

# 2. Start the agent daemon
multica daemon start

# 3. Done — agents in your watched workspaces can now execute tasks on your machine
```

`multica login` автоматически обнаруживает все ваши пространства и добавляет в список наблюдения демона.

<a id="authentication"></a>

## Аутентификация

<a id="browser-login"></a>

### Вход через браузер

```bash
multica login
```

Для нового профиля начните с [Настройки](#setup). После задания адресов `multica login` открывает браузер для OAuth, создаёт персональный токен на 90 дней и обнаруживает пространства.

<a id="remote-login-no-browser-on-this-machine"></a>

### Удалённый вход без браузера на компьютере

```bash
multica login --remote
```

Подходит SSH, контейнерам и облачным виртуальным машинам без доступа браузера к localhost callback. CLI печатает URL; откройте на любом устройстве, войдите, подтвердите и вставьте одноразовый код страницы в терминал. Код привязан к PKCE-запросу этого вызова CLI: только он может обменять код. Однократный, действует 5 минут. `multica setup` тоже принимает `--remote`.

<a id="token-login"></a>

### Вход токеном

```bash
multica login --token <mul_...>
```

Прямая аутентификация персональным токеном для окружений без интерфейса. Пустой `--token=` спрашивает значение интерактивно, исключая его из истории оболочки.

<a id="check-status"></a>

### Проверка статуса

```bash
multica auth status
```

При успешной проверке токена показывает сервер и пользователя. Для собственного сервера с версией сборки — `server_version` в `/api/config` — строка `Server:` дописывает версию и предупреждает в stderr, если CLI новее. Команды, требующие нового сервера, тоже указывают обе версии в ошибке обновления. При сбое проверки изучите ошибку до повторного входа.

<a id="logout"></a>

### Выход

```bash
multica auth logout
```

Удаляет сохранённый токен аутентификации.

<a id="agent-daemon"></a>

## Демон агентов

Демон — локальная среда агентов. Он находит доступные ИИ-CLI компьютера, регистрирует их на сервере и выполняет задачи назначенных агентов.

<a id="start"></a>

### Запуск

```bash
multica daemon start
```

По умолчанию работает в фоне и пишет журнал в каталог состояния своего профиля — **не всегда `~/.multica/`**:

| Профиль | Каталог состояния |
| --- | --- |
| Стандартный, без `--profile` | `~/.multica/` |
| Именованный, `--profile <name>` | `~/.multica/profiles/<name>/` |

Там находятся `daemon.log`, PID фонового демона `daemon.pid` и необработанный аварийный вывод `daemon.err.log`. Последний у исправного демона почти пуст: обычные записи идут в `daemon.log`.

Desktop использует собственный именованный профиль. На компьютере, где запускались оба варианта, существуют и правдоподобно выглядят `~/.multica/daemon.log` и `~/.multica/profiles/<name>/daemon.log`, но записывается только один. Не угадывайте: `multica daemon logs` выводит определённый абсолютный путь, см. [Журналы](#logs).

Для работы на переднем плане при отладке:

```bash
multica daemon start --foreground
```

<a id="following-a-replaced-binary"></a>

#### Переход на заменённый исполняемый файл

CLI-демон периодически сравнивает свою версию сборки с `--version` файла `multica`, который запустит повторно. При различии после `brew upgrade multica`, скачивания или `make build` ждёт завершения работающих задач и переходит на новый файл. Работа не прерывается; занятый демон откладывает перезапуск до следующей проверки, а `multica daemon status` объясняет старую версию.

Это отдельно от опроса самообновления GitHub: его отключение не запрещает переход на самостоятельно установленный файл. Для отключения:

```bash
MULTICA_DAEMON_AUTO_RELOAD=0 multica daemon start
# or
multica daemon start --no-auto-reload
# or persist it
multica config set disable_auto_reload true
```

CLI агентов, codex, claude и другие, обрабатываются иначе: после обновления на месте демон повторно проверяет версию и регистрирует среду **без перезапуска**. Следующие задачи используют новый CLI, доступность Multica не зависит от частоты сторонних релизов.

Демоны Desktop игнорируют оба механизма: жизненным циклом встроенного CLI управляет приложение.

<a id="boot-autostart"></a>

### Автозапуск

Только явный `multica daemon autostart enable` регистрирует демон профиля в ОС для возвращения после перезагрузки или входа. Без этого среда отключается после перезагрузки, очередь остаётся без исполнителя. `daemon start` сам не регистрирует: лишь показывает подсказку при отсутствии регистрации, иначе не вмешивается.

| Платформа | Механизм | Расположение |
| --- | --- | --- |
| Windows | Run текущего пользователя | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, значение `Multica` |
| macOS | launchd LaunchAgent | `~/Library/LaunchAgents/ai.multica.daemon.plist`, при входе |
| Linux | Пользовательский модуль systemd | `~/.config/systemd/user/multica-daemon.service`; без systemd запись XDG в `~/.config/autostart/` |

Каждая запись выполняет `multica daemon start --foreground` своего профиля. Именованные имеют отдельные записи, демоны не конфликтуют. Настройки читаются при старте из профиля (`multica config set ...`). В Windows наследуется окружение вошедшего пользователя. Добавьте каталоги CLI агентов в пользовательский `PATH` Windows для обнаружения при входе. В macOS и Linux регистрация захватывает `PATH` оболочки и обновляет при перезаписи Multica. Остальные переменные задавайте в окружении пользователя. В Linux `enable` объясняет, но не выполняет за вас, `loginctl enable-linger $USER` для старта без входа при загрузке.

```bash
multica daemon autostart enable         # the only thing that registers
multica daemon autostart status         # what is registered, and where
multica daemon autostart status --output json
multica daemon autostart disable        # remove the registration
```

Обновление регистрации: при существующей записи с меткой владения Multica `daemon start` молча переписывает её для нового пути файла после Homebrew или самообновления. Чужая запись того же пути — собственный systemd или ручной LaunchAgent — не обновляется и не перезаписывается. `enable`/`disable` отклоняют её с путём помехи. Обновление также пропускается при внешнем супервизоре: `INVOCATION_ID` systemd не нашего модуля.

`daemon stop` останавливает процесс, сохраняя регистрацию и следующий автозапуск; выключает его `autostart disable`. Отключение не затрагивает работающий демон: Linux удаляет wants-ссылку, оставляя управляемый файл модуля и политику перезапуска текущего сеанса при обновлении файла. В macOS plist удаляется без `launchctl bootout`, процесс под launchd продолжает работу. Демоны Desktop здесь никогда не регистрируются и не обновляются: ими управляет настройка старта демона при запуске приложения.

<a id="stop"></a>

### Остановка

```bash
multica daemon stop
```

<a id="status"></a>

### Состояние

```bash
multica daemon status
multica daemon status --output json
```

Показывает PID, время работы, обнаруженных агентов с причинами пропуска и отслеживаемые пространства.

<a id="logs"></a>

### Журналы

```bash
multica daemon logs              # Last 50 lines
multica daemon logs -f           # Follow (tail -f)
multica daemon logs -n 100       # Last 100 lines
multica daemon logs --profile staging
```

Каждый вызов сначала печатает определённый абсолютный путь, показывая профиль:

```
$ multica daemon logs -n 100
Reading /Users/you/.multica/profiles/desktop-mbp/daemon.log (profile: desktop-mbp)
...
```

Строка идёт в stderr до чтения конца журнала, в том числе с `-f`. Конвейер и перенаправление получают только содержимое:

```bash
multica daemon logs -n 500 | grep ERROR   # the path line is not in the pipe
```

Без `--profile` читается стандартный профиль. Если файла нет, команда сообщает искомый путь: возможно, нужный демон работает в другом профиле. `multica daemon status --profile <name>` подтверждает работающий.

<a id="garbage-collection"></a>

### Сборка мусора

```bash
multica daemon gc --dry-run                    # Preview what would be reclaimed
multica daemon gc --artifacts-only             # Reclaim only regenerable caches
multica daemon gc --max-bytes 20GiB            # Override quota ceiling for this pass
multica daemon gc --output json
```

Освобождает диск рабочих каталогов и кешей по запросу. При работающем демоне текущего профиля и без `--workspaces-root` на другой корень запрос передаётся живому демону, чтобы проверки задач и окружений в памяти оставались авторитетными. При остановленном демоне очистка работает прямо с корнем. `daemon gc` недоступна внутри управляемой задачи агента.

<a id="supported-agents"></a>

### Поддерживаемые агенты

Демон автоматически обнаруживает ИИ-CLI из PATH:

| CLI | Команда | Описание |
|-----|---------|-------------|
| [Claude Code](https://docs.anthropic.com/en/docs/claude-code) | `claude` | Агент программирования Anthropic |
| [Antigravity CLI](https://antigravity.google/docs/cli-install) | `agy` | Google Antigravity CLI |
| [CodeBuddy Code](https://www.codebuddy.ai/docs/cli/quickstart) | `codebuddy` | Tencent CodeBuddy Code: читает `CODEBUDDY.md`, не `CLAUDE.md` |
| [Huawei Cloud CodeArts](https://support.huaweicloud.com/usermanual-cli/codeartsagent_cli_0001.html) | `codearts` | Агент Huawei Cloud с OpenCode-совместимым JSON-протоколом |
| [DevEco Code](https://gitcode.com/openharmony-sig/deveco-code) | `deveco` | OpenHarmony DevEco Code |
| [Codex](https://github.com/openai/codex) | `codex` | Агент OpenAI |
| [GitHub Copilot CLI](https://docs.github.com/en/copilot) | `copilot` | Агент GitHub, модель маршрутизируется по правам вашей учётной записи |
| OpenCode | `opencode` | Агент с открытым исходным кодом |
| Muse Code | `muse` | Muse Session Protocol через `muse serve` |
| ZeroClaw | `zeroclaw` | ACP через `zeroclaw acp`, модель настраивается ZeroClaw |
| [ZCode](https://zcode.z.ai/) | `zcode` / ZCode Desktop | Нативный NDJSON app-server, сеансы, модели, уровни рассуждения, MCP и yolo |
| OpenClaw | `openclaw` | Агент с открытым исходным кодом |
| Hermes | `hermes` | Агент Nous Research |
| [Pi](https://pi.dev/) | `pi` | Агент Pi |
| Oh-My-Pi | `omp` | Агент Oh-My-Pi, форк Pi |
| [Cursor Agent](https://cursor.com/) | `cursor-agent` | Агент Cursor без интерфейса |
| Kimi | `kimi` | Агент Moonshot |
| [Reasonix](https://github.com/esengine/DeepSeek-Reasonix) | `reasonix` | ACP-агент с фокусом DeepSeek; сначала `reasonix setup` |
| Dim | `dim` | ACP-агент DimCode через `dim acp` |
| [Devin CLI](https://docs.devin.ai/cli/quickstart) | `devin` | 3000.3.22+, локальный ACP через `devin acp`, не облачные VM Devin. Сначала `devin auth login`. |
| Kiro CLI | `kiro-cli` | ACP-агент Kiro |
| [Qoder CLI](https://docs.qoder.com/) | `qodercli` | ACP-агент Qoder |
| [Qoder CN CLI](https://help.aliyun.com/en/lingma/qodercli-cn/product-overview/what-is-qoder-cli-cn) | `qoderclicn` | ACP-агент Qoder CN |
| [Trae](https://docs.trae.cn/cli) | `traecli` | ByteDance TRAE CLI, ACP через `traecli acp serve` |
| [Grok Build CLI](https://docs.x.ai/) | `grok` | xAI Grok Build CLI, ACP через `grok agent stdio` |
| [Qwen Code](https://github.com/QwenLM/qwen-code) | `qwen` | Alibaba Qwen Code, `qwen -p` со stream-json |
| [Amp](https://ampcode.com/docs/cli) | `amp` | Локальный `amp --execute --stream-json`; для выполнения без человека нужен `AMP_API_KEY`. Модель задаёт режим Amp. Управляемый MCP и дополнительные сообщения во время работы не поддерживаются. |
| [Factory Droid](https://docs.factory.com/droid-exec/overview) | `droid` | Нативный CLI 1.8.0+, `droid exec` со stream-json; вход или `FACTORY_API_KEY`. Использует `--auto high`; управляемый Multica MCP и дополнительные сообщения не поддерживаются. |
| [QwenPaw](https://github.com/agentscope-ai/QwenPaw) | `qwenpaw` | ACP-агент через `qwenpaw acp`, модель фиксируется собственной конфигурацией |
| [MiniMax Code](https://github.com/MiniMax-AI/minimax-code) | `mcode` | ACP через `mcode acp`; выбор модели и усилий рассуждения и корректировка во время запуска с 0.7.4+ |
| [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) | `dsh` | `dsh --profile multica --stdio`; нужен профиль Multica; читает AGENTS.md и .dsh/skills/ |

Нужен хотя бы один инструмент. Каждый обнаруженный CLI регистрируется как среда выполнения.

Pi и Oh-My-Pi требуют поддержки сигналов с идентичностью процесса ядром для безопасной очистки отделённых инструментов: Linux `pidfd_open`, `pidfd_send_signal`, ядро 5.3+, macOS — проверяемая ядром идентичность. Каждый запуск проверяет операции до старта среды. Неподдерживаемая или запрещённая операция, в том числе песочницей, даёт ошибку совместимости вместо старта без необходимой очистки. Проверяется возможность, не версия ядра; успех не гарантирует право сигнализировать каждому потомку. Ранее заблокированная из-за неподтверждённой очистки работа всё ещё требует проверки и ручного повтора: стартовая проверка не снимает блокировку и не доказывает выход прежних процессов.

<a id="how-it-works"></a>

### Принцип работы

1. При старте демон обнаруживает CLI и регистрирует среду каждого агента в каждом отслеживаемом пространстве.
2. Сервер отправляет сигнал WebSocket при ожидающей работе; демон забирает задачи всех сред одним пакетом. Периодический опрос, по умолчанию 30 секунд, — резерв: сигнал сокращает ожидание, поэтому период не задаёт минимум получения, лишь ограничивает задержку пропущенного сигнала или отключения.
3. При задаче создаётся изолированный рабочий каталог, запускается CLI, результаты передаются потоком.
4. Демон отправляет heartbeat, по умолчанию каждые 15 секунд. Если подтверждения WebSocket перестают приходить, он передаёт heartbeat затронутых сред пакетными HTTP-запросами. Сервер может увеличить интервал между пакетами, но не уменьшить настроенный период.
5. При остановке все среды снимаются с регистрации.

<a id="local-environments"></a>

### Локальные окружения

Раздел **Окружения** справа в задаче показывает серверы и настольные приложения её запусков по компьютерам. URL localhost открывается только на своём компьютере. Два источника:

- **Обнаружение.** В macOS и Linux показывается слушающий TCP процесс с рабочим каталогом внутри каталога запуска. Нужны два последовательных сканирования примерно через 30 секунд, исключающие короткие тестовые серверы. CLI агентов и серверы собственного локального каталога проекта, запущенные пользователем, игнорируются.
- **Объявление.** Репозиторий описывает `.multica/environments.toml`, агент запускает `multica env start <name>`. Демон контролирует окружение после завершения запуска до TTL. Перезапущенный демон подхватывает ещё работающий процесс.

```toml
[environments.web]
label = "Web app"
start = "pnpm dev --port $MULTICA_PORT"
# url defaults to http://localhost:$MULTICA_PORT; set url = "" when there is none
# ready = "http://localhost:$MULTICA_PORT/health"   # defaults to url
# stop = "docker compose down"                      # runs before the process group is signalled
ttl = "24h"                                         # 1m to 7d, default 24h
```

Каждое получает десять портов, от `MULTICA_PORT` до `MULTICA_PORT+9`, без конфликтов параллельных запусков. `start` выполняется через `/bin/sh -c` из каталога с `.multica/` с `PATH` вызывающего. Учётные данные `MULTICA_*` демона не передаются. Вывод записывается под `<workspaces root>/.environments/v1/`, путь печатает `multica env start`. Полный журнал локален; части передаются серверу для боковой панели, как ниже.

```bash
multica env start web          # waits until the ready URL answers below 500, then prints the URL
multica env start web --wait=false
multica env list
multica env stop web
```

Серверы объявленного окружения не показываются повторно как обнаруженные, включая отделённые `start` в собственные группы, пока они в сеансе `start`. Когда окружения одной копии разделяют сервер, например API, после окончания создавшего сервер переходит другому работающему. Если у окружения нет URL и среди процессов настольное приложение, панель показывает его как приложение; Desktop на том же компьютере выводит окно вперёд.

Команды используют учётные данные задачи и работают только внутри запуска. Окружение принадлежит задаче: последующий запуск может показать и остановить созданное предыдущим. Windows пока не поддерживает ни обнаруженные, ни объявленные окружения.

<a id="sidebar-controls"></a>

#### Управление с боковой панели

- **Объявленные:** **+** запускает объявленное последним запуском компьютера на его рабочей копии. Меню предлагает остановку, перезапуск и журналы. Перезапуск читает текущее объявление, нужны существующие копия и `.multica/environments.toml`.
- **Обнаруженные серверы:** только остановка с подтверждением, без захваченного журнала и команды перезапуска.
- **Обнаруженные приложения:** Desktop того же компьютера выводит окно. Остановка и перезапуск с панели недоступны; объявите окружение для управления жизненным циклом.

Старт, остановка и перезапуск требуют участника-человека с доступом к задаче и компьютеру. Компьютер должен быть в сети, демон поддерживать управление; старый требует обновления. Чтению журналов нужен доступ к задаче, не право управления компьютером. Панель работает без активного запуска, CLI выше всё ещё требует его учётные данные.

<a id="logs-shared-with-the-issue"></a>

#### Журналы, доступные задаче

Просмотр читает последние 500 строк объявленного окружения, до 256 КиБ на запрос. При работающем окружении окно запрашивает конец примерно каждые пять секунд. Можно остановить отслеживание, обновить, искать, переносить строки и копировать. Полный журнал читайте на компьютере.

После сбоя автоматически передаются последние две непустые строки до 240 символов каждая. Панель показывает их и без сети, новое чтение требует подключения компьютера.

Перед хранением сервер маскирует секреты в концах журналов и выдержках сбоев. Записи чтения подходят для удаления через десять минут и очищаются каждую минуту. Выдержки сбоя хранятся отдельно с окружением, поэтому эта очистка их не удаляет. Вывод видит каждый с доступом к задаче; не полагайтесь на маскирование для безопасной передачи произвольных журналов.

<a id="configuration"></a>

### Конфигурация

Поведение демона задаётся флагами или окружением:

| Настройка | Флаг | Переменная | По умолчанию |
|---------|------|--------------|---------|
| Период опроса | `--poll-interval` | `MULTICA_DAEMON_POLL_INTERVAL` | `30s`, резерв; WebSocket приносит раньше |
| Верхняя граница опроса получения при исправном WebSocket | `--ws-claim-poll-interval` | `MULTICA_DAEMON_WS_CLAIM_POLL_INTERVAL` | `3m`, независимо от `--poll-interval`; случайное уменьшение даёт `2m30s`–`2m45s`, старые серверы и неопределённое получение сохраняют обычный период |
| Heartbeat | `--heartbeat-interval` | `MULTICA_DAEMON_HEARTBEAT_INTERVAL` | `15s` |
| Уровень журнала | — | `LOG_LEVEL` | `debug`, либо профиль `multica config set log_level <level>`; `LOG_LEVEL` приоритетнее |
| Размер журнала, МБ | — | `MULTICA_DAEMON_LOG_MAX_SIZE_MB` | `20`, либо профиль `daemon_log_max_size_mb` |
| Число файлов ротации | — | `MULTICA_DAEMON_LOG_MAX_BACKUPS` | `5`, либо профиль `daemon_log_max_backups` |
| Возраст журналов, дни | — | `MULTICA_DAEMON_LOG_MAX_AGE_DAYS` | `30`, либо профиль `daemon_log_max_age_days` |
| Тайм-аут агента | `--agent-timeout` | `MULTICA_AGENT_TIMEOUT` | `0`, без предела, ограничивают watchdog |
| Watchdog простоя | — | `MULTICA_AGENT_IDLE_WATCHDOG` | `2h`; `0` выключает watchdog простоя и инструмента. Codex `clock.sleep` приостанавливает таймер до конца сна или объявленного срока, максимум `12h` |
| Watchdog инструмента | — | `MULTICA_AGENT_TOOL_WATCHDOG` | Как у простоя; `0` никогда не останавливает во время вызова |
| Смысловая неактивность Codex | `--codex-semantic-inactivity-timeout` | `MULTICA_CODEX_SEMANTIC_INACTIVITY_TIMEOUT` | Большее из бюджетов простоя и инструмента либо `10m` при отключённых watchdog. В `clock.sleep` ждёт не меньше этого и до объявленного конца, максимум `12h`, плюс до `1m` |
| Первый ход Codex без прогресса | — | `MULTICA_CODEX_FIRST_TURN_TIMEOUT` | `0`, сохраняет встроенные `60s` |
| Согласование Codex | `--codex-handshake-timeout` | `MULTICA_CODEX_HANDSHAKE_TIMEOUT` | `30s`; `thread/start` и `thread/resume` — `60s`; явное значение заменяет оба глобально |
| Прерывание хода Codex | — | `MULTICA_CODEX_TURN_INTERRUPT_TIMEOUT` | `2s` на подтверждение `turn/interrupt` и `turn/completed`; на медленных компьютерах настройте по записанной задержке |
| Watchdog простоя OpenCode | — | `MULTICA_OPENCODE_IDLE_WATCHDOG` | `10m`; `0` возвращает к общему watchdog, не может продлить его |
| Параллельные задачи | `--max-concurrent-tasks` | `MULTICA_DAEMON_MAX_CONCURRENT_TASKS` | `20` |
| ID демона | `--daemon-id` | `MULTICA_DAEMON_ID` | Постоянный UUID `~/.multica/daemon.id`, общий профилям |
| Имя устройства | `--device-name` | `MULTICA_DAEMON_DEVICE_NAME` | Имя хоста |
| Имя среды | `--runtime-name` | `MULTICA_AGENT_RUNTIME_NAME` | `Local Agent` |
| Рабочий корень | — | `MULTICA_WORKSPACES_ROOT` | `~/multica_workspaces` |
| Очистка включена | — | `MULTICA_GC_ENABLED` | `true`; `false`/`0` выключает |
| Период очистки | — | `MULTICA_GC_INTERVAL` | `2h` |
| TTL очистки задач в конечных состояниях, архивных чатов, обсуждений документов и слитых веток | — | `MULTICA_GC_TTL` | `24h` |
| TTL завершённых задач | — | `MULTICA_GC_COMPLETED_TASK_TTL` | `14d`; `0` выключает |
| TTL неизменённых копий открытых задач | — | `MULTICA_GC_UNCHANGED_CHECKOUT_TTL` | `24h`; `0` выключает |
| TTL простаивающих копий активных чатов | — | `MULTICA_GC_IDLE_CHAT_CHECKOUT_TTL` | `7d`; `0` выключает |
| TTL осиротевших без `.gc_meta.json` | — | `MULTICA_GC_ORPHAN_TTL` | `72h` |
| TTL артефактов завершённых задач | — | `MULTICA_GC_ARTIFACT_TTL` | `12h`; `0` выключает |
| Шаблоны артефактов | — | `MULTICA_GC_ARTIFACT_PATTERNS` | `node_modules,.next,.turbo,dist,build,out,.vite,.cache,.nuxt,.svelte-kit,coverage,.parcel-cache,.pnpm-store,target,.venv,venv,__pycache__,.pytest_cache,.mypy_cache,.ruff_cache,.tox,DerivedData,Pods,.gradle,.dart_tool,.build` |
| Квота диска `WorkspacesRoot` | — | `MULTICA_GC_MAX_BYTES` | `50GiB`, принимает байты или `KB`/`KiB`/`MB`/`MiB`/`GB`/`GiB`/`TB`/`TiB`; `0` выключает |
| TTL кеша репозиториев `.repos` | — | `MULTICA_GC_REPO_TTL` | `720h`, 30 дней; `0` выключает |
| Обслуживание кеша | — | `MULTICA_GC_REPO_MAINTENANCE_ENABLED` | `true`; `false`/`0` выключает только тяжёлое обслуживание Git |
| Возраст удаления при обслуживании | — | `MULTICA_GC_REPO_PRUNE_AGE` | `7d` |
| Частичный клон `--filter=blob:none` | — | `MULTICA_REPO_PARTIAL_CLONE` | `true`, полный клон при отсутствии поддержки |
| TTL сеансов Codex `~/.codex/multica-sessions/` | — | `MULTICA_GC_CODEX_SESSION_TTL` | `336h`, 14 дней; `0` выключает |
| TTL осиротевших Claude `~/.claude/projects/` | — | `MULTICA_GC_CLAUDE_SESSION_TTL` | `336h`, 14 дней; `0` выключает |
| TTL памяти Hermes, `memories/` на агента | — | `MULTICA_GC_HERMES_MEMORY_TTL` | `2160h`, 90 дней; `0` выключает |
| TTL сеансов Hermes, `state.db` на диалог | — | `MULTICA_GC_HERMES_SESSION_TTL` | `336h`, 14 дней; `0` выключает |
| TTL старых временных `multica-task-*` без блокировки | — | `MULTICA_GC_TASK_TEMP_LEGACY_TTL` | `0`, выключен; включается длительностью |
| Дополнительные CA TLS | — | `MULTICA_CA_BUNDLE` | Пусто; PEM с CA сверх системных для API TLS CLI и демона. В Windows и macOS также доверяется `SSL_CERT_FILE`; передаётся запускам |

<a id="workspace-garbage-collection"></a>

#### Очистка рабочих каталогов

Демон периодически сканирует `MULTICA_WORKSPACES_ROOT`. Защита активного каталога использует реальный путь: символическая ссылка или junction Windows и цель защищены одинаково.

- **Полная очистка задачи:** для задач категории `done` или `closed` и архивных чатов `MULTICA_GC_TTL` отсчитывается с последнего обновления задачи или чата. Для обсуждений документов — с конца последнего запуска.
- **Слитые ветки:** у открытых задач тот же TTL отсчитывается с завершения задачи, а не слияния. Демон может удалить весь каталог задачи, если хотя бы одна рабочая копия слита в удалённую ветку по умолчанию, остальные слиты или не изменены, а `workdir/` не содержит других нескрытых объектов. Иначе он может удалить отдельные подходящие рабочие копии.
- **Освобождение неизменённых и простаивающих копий:** у открытых задач чистый `workdir/<repo>` только для чтения без незакоммиченного, неотслеживаемых неигнорируемых файлов и неотправленных коммитов удаляется после `MULTICA_GC_UNCHANGED_CHECKOUT_TTL`, по умолчанию `24h`, с сохранением `logs/`, `output/`. У активного чата чистая отправленная копия `workdir/<repo>` удаляется после `MULTICA_GC_IDLE_CHAT_CHECKOUT_TTL`, по умолчанию `7d`, с сохранением метаданных и истории; следующий ход получает код по необходимости.
- **Предел хранения завершённой задачи:** `MULTICA_GC_COMPLETED_TASK_TTL` полностью удаляет неактивную задачу, когда возраст `completed_at` её `.gc_meta.json` превышает срок, даже при открытом родителе. Нужна успешная проверка статуса родителя; активное окружение никогда не удаляется, а `local_directory` никогда не удаляется полностью. Повтор получает свежее окружение вместо удалённого.
  - По умолчанию `14d` и в Multica Cloud, и на собственных серверах. `0` отключает только этот предел времени. Остальные правила очистки продолжают действовать.
  - Удаление окружения уничтожает оставленное агентом незакоммиченное или неотправленное, `output/` и `logs/`. Сеансы Codex на диалог, изолированные по обсуждению, назначению, чату или документу, находятся вне `MULTICA_WORKSPACES_ROOT` со своим TTL. Повтор возобновит прежний сеанс, но со свежим кодом. Выбирайте срок с учётом этого компромисса и заметно больше `MULTICA_GC_INTERVAL`: защита активного корня покрывает работающую задачу, а не ожидающее, ещё не полученное продолжение.
- **Осиротевшие каталоги:** без `.gc_meta.json`, например после сбоя демона, удаляются по `MULTICA_GC_ORPHAN_TTL`.
- **Только артефакты:** после `MULTICA_GC_ARTIFACT_TTL` завершённой задачи с открытым родителем удаляются восстанавливаемые результаты под `workdir/` с именами из `MULTICA_GC_ARTIFACT_PATTERNS`. Отслеживаемые файлы, вложенные `.git`, символические ссылки и junction сохраняются. Общие имена `dist`, `build`, `out`, `target`, `venv`, `coverage` требуют подтверждения `.gitignore` внутри рабочей копии. Демон также освобождает точные управляемые пути `codex-home`: `.sandbox-bin`, `.tmp/plugins`, `.tmp/marketplaces`, `cache/remote_plugin_catalog`. Старые метаданные без `completed_at` допускают эту управляемую очистку после простоя `.gc_meta.json` в течение `MULTICA_GC_ORPHAN_TTL`. Остальное — код, `.git`, `output/`, `logs/`, `.gc_meta.json`, вход, конфигурация и сеансы Codex — сохраняется для продолжения. Те же имена действуют для неархивированных чатов с управляемым каталогом после успешной проверки статуса и срока `MULTICA_GC_ARTIFACT_TTL` последнего запуска. Успешная очистка исключает повторное сканирование этого запуска; следующий завершённый снова подходит после той же задержки.
- **Управляемые кеши:** точные пути выше освобождаются для *любого* вида задачи после `MULTICA_GC_ARTIFACT_TTL`, не только открытой задачи. Даже если родитель требует сохранить каталог — активный чат или ещё работающий запуск автопилота — либо родитель недоступен в этом проходе: содержимое восстанавливается следующим запуском. Работающая на каталоге задача никогда не затрагивается. `MULTICA_GC_ARTIFACT_TTL=0` отключает это вместе с остальной очисткой артефактов.
- **Вытеснение по квоте LRU:** при превышении `MULTICA_GC_MAX_BYTES` в `MULTICA_WORKSPACES_ROOT`, по умолчанию `50GiB`, `0` выключает, демон удаляет неактивное от старого к новому строго по уровням: завершённые каталоги задач, восстанавливаемые артефакты неактивных задач, чистые неизменённые или слитые worktree, затем чистые отправленные неактивные worktree с наибольшим простоем. При вытеснении по квоте пропускаются работающие задачи, активные локальные окружения и каталоги записей `local_directory`.

  Перед удалением целого каталога задачи по квоте или для освобождения слитой ветки демон проверяет незакоммиченную и неотправленную работу в найденных Git-репозиториях, включая вложенные репозитории и инициализированные подмодули. Если состояние Git проверить нельзя, каталог пропускается. **Обычное удаление по сроку хранения не требует чистой рабочей копии.** До истечения срока отправьте работу и сохраните нужные файлы за пределами каталога задачи. Предварительный просмотр доступен через `multica daemon gc --dry-run`; `multica daemon gc --artifacts-only` освобождает только восстанавливаемые файлы.

- **Кеш репозиториев и обслуживание:** bare-клоны `.repos/` — общие хранилища объектов. Каталог задачи — их `git worktree`, не отдельный клон; его `.git` только указатель. Новые кеши по умолчанию используют `--filter=blob:none` (`MULTICA_REPO_PARTIAL_CLONE`) с переходом на полный клон без поддержки; `git fetch --prune origin` убирает удалённые ветки. Кеш удаляется только при всех условиях: репозиторий больше не привязан к отслеживаемым пространствам, worktree не осталось, задачи не создавали из него worktree в течение `MULTICA_GC_REPO_TTL`. Старый кеш без отметки не считается древним: отсчёт начинается с первого заметившего его прохода, обновление не стирает кеши. Следующая нужда клонирует заново; ошибочное удаление стоит клонирования, не сбоя.

  Короткая очистка worktree и подходящих кешей идёт в каждом проходе, даже при активных агентах. Тяжёлые `git reflog expire` и `git gc --prune` с `MULTICA_GC_REPO_PRUNE_AGE`, по умолчанию `7d`, выполняются для репозитория без активного worktree или окружения. Получение кода или новая задача автоматически прерывает обслуживание; оно остаётся на следующий проход. `MULTICA_GC_REPO_MAINTENANCE_ENABLED=false` отключает только тяжёлые команды, не очистку worktree и кешей.

- **Подготовка зависимостей worktree:** репозиторий объявляет игнорируемые пути в `.multica/worktree.toml` — `cow`, `shared`, необязательный `copy_budget` — или построчном совместимом `.worktreeinclude`, чтобы использовать тяжёлые зависимости без переустановки. `cow` копирует при записи: `clonefile` macOS APFS, `FICLONE` Linux Btrfs/XFS, с обычным копированием в пределах бюджета, по умолчанию `2 GiB` / `50,000` объектов. `shared` создаёт символические ссылки или junction Windows, безопасно отсоединяемые до удаления worktree. Принимаются только относительные, игнорируемые и неотслеживаемые пути.
- **Осиротевшие расшифровки Claude Code:** каталоги `<CLAUDE_CONFIG_DIR|~/.claude>/projects/`, чей каталог задачи под `MULTICA_WORKSPACES_ROOT` больше не существует, удаляются после `MULTICA_GC_CLAUDE_SESSION_TTL`, по умолчанию `14d`, `0` выключает. Только строго соответствующие `MULTICA_WORKSPACES_ROOT` пути: проекты пользователя вне Multica не затрагиваются.
- **Сеансы Hermes:** расшифровка диалога `state.db` хранится в `<profile dir>/hermes-sessions/<agent-id>/<hermes-profile>/<conversation>/` вне задач для продолжения, см. [Память агента Hermes](#hermes-agent-memory). Неиспользуемая в течение `MULTICA_GC_HERMES_SESSION_TTL` расшифровка удаляется. Срок совпадает с Codex, не памятью выше: полная расшифровка при очистке приводит к новому обсуждению с сообщением о потере продолжения, а не забывшему обучение агенту. Занятое работающей задачей хранилище не очищается.
- **Память Hermes:** долговременные `memories/` агента находятся в `<profile dir>/hermes-state/<agent-id>/<hermes-profile>/` вне задач, переживая запуски и задачи, см. [Память агента Hermes](#hermes-agent-memory). Неиспользование `MULTICA_GC_HERMES_MEMORY_TTL` ведёт к удалению, гарантируя окончательную очистку памяти удалённого агента. Большой срок намерен: несколько Markdown-файлов, удаление заметно как потеря памяти, не промах кеша. Занятое работающей задачей хранилище не очищается.
- **Временные каталоги:** каждая задача получает отдельный `multica-task-*` под системным `/tmp` или `MULTICA_AGENT_TEMP_BASE`, передаваемый как `TMPDIR`/`TMP`/`TEMP`. В Windows наследуются пользовательские `TMP`/`TEMP` демона: общий `/tmp` Git Bash всех живых процессов пользователя нельзя направлять в удаляемый каталог задачи. `TMPDIR` остаётся отдельным, а у Claude Code `CLAUDE_CODE_TMPDIR` по умолчанию указывает на него, если пользователь не переопределил. Каталог удаляется при завершении, но не при принудительном выходе демона и не при открытом файле — особенно в Windows с блокирующим дескриптором. Поскольку пути вне `MULTICA_WORKSPACES_ROOT`, пропущенное удаление прежде накапливалось бессрочно. Теперь каждый проход проверяет временный корень. Жизнеспособность определяется `.task_lock`, той же рекомендательной блокировкой ОС, что корень окружения, освобождаемой ядром при смерти владельца, а не возрастом. Используемый каталог не удаляется при любом возрасте, даже другого демона с общим корнем; лишившийся владельца удаляется следующим проходом независимо от новизны. Старые демоны не оставляют файл блокировки, доказать состояние нельзя, доступен лишь возраст. Их очистка — явное решение оператора: `MULTICA_GC_TASK_TEMP_LEGACY_TTL` по умолчанию `0`, сохраняет. Задайте длительность только после уверенности, что старые демоны без блокировки не выполняют задачи: они могут длиться неделями без стандартного тайм-аута, другой профиль может использовать старый файл, а корень общий всем. TTL способен удалить ещё используемый `TMPDIR`. Каждый проход пишет число оставленных таких каталогов. Даже с TTL каталог без содержимого задачи по возрасту не удаляется: старый пустой остаток или оболочка после сбоя между созданием и публикацией блокировки неотличимы от создаваемой сейчас. Удаление лишило бы стартующую задачу `TMPDIR`; такие оболочки занимают считаные байты. Проверяются только имена с `multica-task-`, поскольку корень общий другим программам. Недоступный для чтения каталог не затрагивается.

Шаблоны — только имена: содержащие `/` или `\` молча отбрасываются, поддеревья `.git` не обходятся. Кеш Codex выбирается точным относительным путём: собственная `.sandbox-bin` репозитория не удаляется без явного добавления имени в `MULTICA_GC_ARTIFACT_PATTERNS`. `MULTICA_GC_ARTIFACT_PATTERNS` **заменяет** стандартный список: включите нужные исходные значения. `MULTICA_GC_ARTIFACT_TTL=0` отключает все артефакты, включая управляемый кеш Codex.

`multica daemon disk-usage` показывает `.repos` отдельно, не в суммах задач: все получают код из общего кеша, отнесение к каждому дало бы двойной счёт. В `--by-task` столбец `MODE` отмечает выполнение на месте как `in place`, а JSON — `local_directory: true` при наличии в метаданных. Кеш очищается по расписанию выше, не сменой статуса задачи; его сохранение после удаления всех каталогов нормально.

Переопределения отдельных инструментов:

| Переменная | Описание |
|----------|-------------|
| `MULTICA_CLAUDE_PATH` | Путь к исполняемому файлу `claude` |
| `MULTICA_CLAUDE_MODEL` | Переопределение модели Claude |
| `MULTICA_CLAUDE_ARGS` | Дополнительные аргументы Claude Code по умолчанию |
| `MULTICA_ANTIGRAVITY_PATH` | Путь к `agy` |
| `MULTICA_ANTIGRAVITY_MODEL` | Модель Antigravity |
| `MULTICA_CODEBUDDY_PATH` | Путь к `codebuddy` |
| `MULTICA_CODEBUDDY_MODEL` | Модель CodeBuddy |
| `MULTICA_CODEBUDDY_ARGS` | Дополнительные аргументы CodeBuddy по умолчанию |
| `MULTICA_CODEARTS_PATH` | Путь к стартовой команде или файлу `codearts` |
| `MULTICA_CODEARTS_MODEL` | Модель CodeArts |
| `MULTICA_DEVECO_PATH` | Путь к `deveco` |
| `MULTICA_DEVECO_MODEL` | Модель DevEco Code |
| `MULTICA_CODEX_PATH` | Путь к `codex` |
| `MULTICA_CODEX_MODEL` | Модель Codex |
| `MULTICA_CODEX_ARGS` | Дополнительные аргументы Codex по умолчанию |
| `MULTICA_COPILOT_PATH` | Путь к `copilot` |
| `MULTICA_COPILOT_MODEL` | Модель Copilot. GitHub маршрутизирует модели по правам учётной записи, поэтому выбор может не учитываться |
| `MULTICA_OPENCODE_PATH` | Путь к `opencode` |
| `MULTICA_OPENCODE_MODEL` | Модель OpenCode |
| `MULTICA_OPENCLAW_PATH` | Путь к `openclaw` |
| `MULTICA_OPENCLAW_MODEL` | Зарегистрированный ID агента OpenClaw по умолчанию. `runtime_config.model_override` агента постоянно переопределяет базовую модель всех вновь полученных запусков до изменения или очистки |
| `MULTICA_OPENCLAW_CLI_TIMEOUT` | Срок каждого `openclaw config ...` при подготовке, по умолчанию 30 секунд; принимает `45s` или `45`. Увеличьте при медленном старте CLI. Также читается из `backends.openclaw.cli_timeout` конфигурации CLI |
| `MULTICA_HERMES_PATH` | Путь к `hermes` |
| `MULTICA_HERMES_MODEL` | Модель Hermes |
| `MULTICA_PI_PATH` | Путь к `pi` |
| `MULTICA_PI_MODEL` | Модель Pi |
| `MULTICA_CURSOR_PATH` | Путь к `cursor-agent` |
| `MULTICA_CURSOR_MODEL` | Модель Cursor Agent |
| `MULTICA_KIMI_PATH` | Путь к `kimi` |
| `MULTICA_KIMI_MODEL` | Модель Kimi |
| `MULTICA_REASONIX_PATH` | Путь к `reasonix` |
| `MULTICA_REASONIX_MODEL` | Модель Reasonix |
| `MULTICA_DIM_PATH` | Путь к `dim` |
| `MULTICA_DIM_MODEL` | Модель Dim |
| `MULTICA_DEVIN_PATH` | Путь к `devin` |
| `MULTICA_DEVIN_MODEL` | Модель Devin |
| `MULTICA_KIRO_PATH` | Путь к `kiro-cli` |
| `MULTICA_KIRO_MODEL` | Модель Kiro |
| `MULTICA_QODER_PATH` | Путь к `qodercli` |
| `MULTICA_QODER_MODEL` | Модель Qoder |
| `MULTICA_QODERCLICN_PATH` | Путь к `qoderclicn` |
| `MULTICA_QODERCLICN_MODEL` | Модель Qoder CN |
| `MULTICA_TRAECLI_PATH` | Путь к `traecli` |
| `MULTICA_TRAECLI_MODEL` | Идентификатор модели из каталога авторизованного traecli, например `Doubao-Seed-2.1-Pro` |
| `MULTICA_GROK_PATH` | Путь к `grok`; по умолчанию `grok` из PATH, часто `~/.grok/bin/grok` |
| `MULTICA_GROK_MODEL` | Модель Grok, например `grok-4.5` |
| `MULTICA_QWEN_PATH` | Путь к `qwen` |
| `MULTICA_QWEN_MODEL` | Модель Qwen Code |
| `MULTICA_QWEN_ARGS` | Общие аргументы Qwen демона с разбором POSIX shellword; управляемые флаги протокола фильтруются |
| `MULTICA_AMP_PATH` | Путь к `amp` |
| `MULTICA_AMP_MODEL` | Режим Amp, например `high`; пустое оставляет выбор Amp по умолчанию |
| `MULTICA_AMP_ARGS` | Поддерживаемые параметры Amp, например `--features fast`; переопределения протокола, исполнителя, запроса и режима фильтруются |
| `MULTICA_DROID_PATH` | Путь к нативному `droid` |
| `MULTICA_DROID_MODEL` | Идентификатор модели Droid, по умолчанию собственная конфигурация Droid |
| `MULTICA_DROID_ARGS` | Общие аргументы Droid, например `--reasoning-effort high`; управляемые флаги протокола, запроса, сеанса и рабочего каталога фильтруются |
| `MULTICA_QWENPAW_PATH` | Путь к `qwenpaw` |
| `MULTICA_QWENPAW_ARGS` | Общие аргументы QwenPaw с разбором POSIX shellword; управляемые флаги протокола фильтруются |
| `MULTICA_MCODE_PATH` | Путь к `mcode` |
| `MULTICA_DSH_PATH` | Путь к `dsh` |
| `MULTICA_DSH_MODEL` | Идентификатор модели каталога dsh, например `deepseek-official/deepseek-chat` |

Если ранее созданная обёртка `~/.multica/hooks` стоит первой в `PATH` и снова вызывает то же имя команды, демон пропускает каталог hooks при обнаружении встроенных агентов и сохраняет реальный путь файла за ним. Если оболочка всё ещё рекурсивно вызывает `claude`, `codex` или `hermes`, уберите hooks из её стартового файла либо замените тело обёртки абсолютным `exec /path/to/real-binary "$@"`.

Qoder и Qoder CN запускаются как `qodercli --yolo --acp` и `qoderclicn --yolo --acp`: их режим ACP без проверки разрешений не блокирует инструменты интерактивным подтверждением при работе без интерфейса.

Qwen Code запускается как `qwen -p <prompt> --output-format stream-json`. Инструкция записывается в `QWEN.md`. При управляемом `mcp_config` демон создаёт отдельный JSON с правами 0600, передаёт через `--mcp-config <path>` и удаляет после выхода процесса. Null-конфигурация сохраняет собственные настройки MCP Qwen Code.

<a id="mcp_config-on-acp-runtimes"></a>

#### `mcp_config` в средах ACP

Среды ACP — Hermes, Kimi, Kiro, Grok, Qoder, Reasonix, Trae, QwenPaw, MiniMax Code, Dim и пользовательские профили с соответствующим `protocol_family` — получают серверы MCP **по протоколу сеанса ACP**, не файлом. Демон преобразует `mcp_config` агента в массив `McpServer` ACP и отправляет с `session/new`, затем повторно при продолжении: `session/resume` для Hermes, Kimi, Qoder, Reasonix и `session/load` для Kiro, Grok, Trae, QwenPaw, Dim, MiniMax Code. Продолженная задача сохраняет инструменты. MiniMax Code загружает прежний сеанс через `session/load`; CLI без заявленной загрузки создаёт новый.

Собственная конфигурация среды не записывается, не читается и не объединяется. `~/.hermes/…`, `~/.jcode/mcp.json` и подобные остаются нетронутыми; серверы агента следуют с задачами, а не устанавливаются на компьютер.

Перед диагностикой отсутствующего инструмента MCP учитывайте:

- **`mcp_config` требует каноническую оболочку** `{"mcpServers": {"<name>": {…}}}`. Собственные конфигурации сред с вложением `servers`, `mcp`, `mcp_servers` сохраняются как есть, но не дают серверов; демон предупреждает с найденным ключом. Записи имеют форму Claude: `command`/`args`/`env` для stdio, `url`/`headers`/`type` для удалённых.
- **Удалённые транспорты зависят от заявленных возможностей.** ACP v1 считает отсутствующую возможность неподдерживаемой: `http` и `sse` отбрасываются с предупреждением, если ответ `initialize` не содержит соответствующего true в `agentCapabilities.mcpCapabilities`. Проверенное исключение — встроенный Hermes: не заявляет `mcpCapabilities`, но принимает оба, поэтому они передаются. Исключение только для файла Hermes, не пользовательского профиля с `protocol_family: hermes`, у которого стандартное правило. Stdio не ограничивается.

Если настроенный сервер не даёт инструментов, сначала проверьте предупреждения демона, затем предоставление инструментов модели самой средой: некоторые ACP-адаптеры фильтруют профиль инструментов после подключения.

QwenPaw запускается как `qwenpaw acp --workspace <per-task dir>`. Инструкция пишется в `AGENTS.md`, привязанные навыки — в `<per-task dir>/skills/` с манифестом `skill.json` для собственного обнаружения QwenPaw. `acp` и `--workspace` зарезервированы, `custom_args` не переопределяет их. У QwenPaw нет `MULTICA_QWENPAW_MODEL`: `session/set_model` меняет общую постоянную конфигурацию агента вместо сеанса, поэтому Multica не передаёт модель, оставляя её QwenPaw.

MiniMax Code запускается через `mcode acp`, инструкция — в `AGENTS.md`, навыки — под `.minimax/skills/`. Выбор показывает модели и `thinkingEffort` от `mcode acp`, проверено на 0.7.4; старый CLI без обоих оставляет список пустым. Выбранные модель и уровень применяются к сеансу. Корректировка запуска использует `mcode/session/steer` в MCode 0.7.4+. MCode заявляет `loadSession` с 0.1.3, поэтому следующий запуск загружает прежний сеанс; без возможности начинается новый.

<a id="hermes-agent-memory"></a>

#### Память агента Hermes

В Windows обнаруженные Hermes 0.22+ используют принадлежащий демону шлюз на переднем плане для каждого изолированного домашнего каталога задачи. Демон ждёт резервирования старта перед ACP, выполняющим согласование готовности. Шлюз и потомки инструментов остаются в Windows Job Object и завершаются при очистке или отмене; задания агентов не допускают отделения. Другие платформы, старые и неопознанные версии сохраняют прежний старт ACP.

Hermes обнаруживает навыки только из собственного домашнего каталога, поэтому привязка навыков Multica создаёт наложение `HERMES_HOME` на задачу. Долговременная память `memories/` **не** находится внутри него: она связана с постоянным хранилищем:

```
<profile dir>/hermes-state/<agent-id>/<hermes-profile>/
```

Один агент сохраняет память между запусками и задачами. `<hermes-profile>` — выбранный профиль: `default`, именованный из `-p/--profile` или `active_profile`, либо хеш нестандартного `HERMES_HOME` вне дерева. Другой профиль даёт отдельную линию памяти, как модель изолированного экземпляра самого Hermes.

Особенности:

- **Память отдельная на агента, но локальная среде.** Другие агенты её не видят, пользовательский `~/.hermes/memories` не читается и не меняется. Хранилище лежит в профиле Multica этой среды и **не** следует на другой компьютер: у агента двух сред отдельная память на каждой. Остальное — вход, конфигурация, плагины — разделяется символическими ссылками из настоящего домашнего каталога пользователя, отдельный вход агенту не нужен.
- **Для переноса прежней локальной памяти** один раз скопируйте: `cp -R ~/.hermes/memories/. "<profile dir>/hermes-state/<agent-id>/default/"`. Для очистки памяти удалите каталог.
- **История диалога тоже отдельная.** Сеансы ACP в `<HERMES_HOME>/state.db` связываются с `<profile dir>/hermes-sessions/<agent-id>/<hermes-profile>/<issue-id | chat_\<chat-session-id\>>/`, чтобы следующий ход продолжал настоящую расшифровку. Разделение на диалог, не агента, намеренное: задачи диалога последовательны и пишут по одной, разные задачи не разделяют базу. Без возможности создать ссылку, например Windows без прав, база остаётся внутри задачи без изменений. Возможность ссылки проверяется до перемещения; копирование не применяется, иначе записи SQLite попали бы в отбрасываемый следующей задачей файл.
- **Параллельная память одного агента определяется последней записью.** Hermes переписывает файлы целиком; одновременные задачи могут перезаписать друг друга.
- **На практике каждый агент Hermes получает наложение** и постоянную память. Демон создаёт его при навыках, но сервер дописывает встроенные навыки Multica каждому (`LoadAgentSkillBundles`), список не пуст. Пустой список собственных навыков не отключает наложение и не возвращает `~/.hermes/memories` компьютера.

`MULTICA_CLAUDE_ARGS`, `MULTICA_CODEX_ARGS`, `MULTICA_CODEBUDDY_ARGS`, `MULTICA_QWEN_ARGS`, `MULTICA_AMP_ARGS`, `MULTICA_DROID_ARGS`, `MULTICA_QWENPAW_ARGS` разбираются с кавычками POSIX shellword: `--model "gpt-5.1 codex" --sandbox read-only` разделяется как командная строка. Порядок аргументов: встроенные значения Multica, общие значения окружения демона, затем `custom_args` агента из задачи.

<a id="self-hosted-server"></a>

### Собственный сервер

Самый простой способ подключения:

```bash
# With no saved addresses or URL overrides, connect to localhost
multica setup self-host

# Or for on-premise with custom domains:
multica setup self-host --server-url https://api.example.com --app-url https://app.example.com
```

Ручная настройка:

```bash
# Set URLs individually
multica config set server_url http://localhost:8080
multica config set app_url http://localhost:3000

# For production with TLS:
# multica config set server_url https://api.example.com
# multica config set app_url https://app.example.com

multica login
multica daemon start
```

<a id="profiles"></a>

### Профили

Профили позволяют несколько демонов одного компьютера, например для рабочей и тестовой среды.

```bash
# Set up a staging profile
multica setup self-host --profile staging --server-url https://api-staging.example.com --app-url https://staging.example.com

# Check the daemon that setup started
multica daemon status --profile staging

# Check the default profile separately
multica daemon status
```

Каждый имеет каталог конфигурации `~/.multica/profiles/<name>/`, состояние демона, порт работоспособности и рабочий корень. В каталоге также находятся собственные `daemon.log`, `daemon.err.log`, `daemon.pid`, `daemon.port`. Структура: [Запуск](#start); используйте `--profile <name>` с `daemon status` / `daemon logs`. Обычно порт выводится из профиля. При отказе ОС демон занимает свободный loopback-порт и пишет фактический в `daemon.port` для команд жизненного цикла. Запись действительна только при живом демоне; не редактируйте её для настройки порта.

<a id="workspaces"></a>

## Рабочие пространства

<a id="working-with-multiple-workspaces"></a>

### Работа с несколькими пространствами

Каждая команда работает с одним пространством. Приоритет выбора:

1. Флаг команды `--workspace-id <id>`.
2. Переменная `MULTICA_WORKSPACE_ID`.
3. Пространство текущего профиля, заданное `multica workspace switch` или `multica login`.

Обычно переключайте через `multica workspace switch <id|slug>`. Для скриптов и работы без интерфейса без сохранённого состояния используйте `--workspace-id` или окружение. `multica config set workspace_id <id>` — низкоуровневый эквивалент `switch`, записывающий то же без проверки доступа.

Для полной изоляции организаций или учётных записей — разных токенов, демонов, каталогов — используйте `--profile <name>`. У каждого профиля своё пространство по умолчанию.

<a id="list-workspaces"></a>

### Список пространств

```bash
multica workspace list
multica workspace list --full-id
multica workspace list --output json
```

Текущее помечено `*`. Таблица показывает короткие UUID; `--full-id` выводит канонические. С токеном задачи список содержит только пространство запуска.

<a id="switch-default-workspace"></a>

### Переключение пространства по умолчанию

```bash
multica workspace switch <workspace-id>
multica workspace switch <slug>
```

Проверяет доступ и задаёт пространство текущему профилю. Следующие команды без `--workspace-id` и `MULTICA_WORKSPACE_ID` используют его. Добавьте `--profile` для изменения другого профиля.

<a id="get-details"></a>

### Подробности пространства

```bash
multica workspace get <workspace-id>
multica workspace get <workspace-id> --output json
```

Без `<workspace-id>` выбирается текущее, поэтому `multica workspace get` также отвечает, какое пространство используется.

<a id="list-members"></a>

### Список участников

```bash
multica workspace member list <workspace-id>
```

<a id="repositories--sparse-checkout"></a>

### Репозитории и разреженные рабочие копии

```bash
# Manage workspace repositories (optional cone-mode sparse checkout defaults)
multica repo list
multica repo add https://github.com/org/monorepo --sparse-paths apps/web,packages/ui
multica repo add https://github.com/org/monorepo --clear-sparse-paths
multica repo remove https://github.com/org/monorepo

# Check out a repository inside an agent task (with optional sparse-checkout overrides)
multica repo checkout https://github.com/org/monorepo [--ref <ref>] [--fresh] \
  [--sparse-paths apps/web,packages/ui | --no-sparse]
```

Разреженная копия в режиме cone создаёт только перечисленные относительные каталоги и корневые файлы. Приоритет: `--no-sparse`, CLI `--sparse-paths`, проектные `github_repo` `sparse_paths` через `multica project resource add/update --sparse-paths` и `update --clear-sparse-paths`, затем `sparse_paths` репозитория пространства, затем полная копия. `--no-sparse` действует только для новой копии, например первой в задаче или с `--fresh`, удаляющим незакоммиченное. Сохранённая копия сохраняет разреженность. Для расширения без потери работы используйте `git -C <path> sparse-checkout add <dir>` или `git -C <path> sparse-checkout disable` для всей копии.

<a id="issues"></a>

## Задачи

<a id="list-issues"></a>

### Список задач

```bash
multica issue list
multica issue list --include-closed
multica issue list --status in_progress
multica issue list --blocked
multica issue list --priority urgent --assignee "Agent Name"
multica issue list --assignee-id 5fb87ac7-23b5-4a7a-81fa-ed295a54545d
multica issue list --full-id
multica issue list --limit 20 --output json
multica issue list --status todo --sort position       # board order (the default)
multica issue list --sort created_at --direction desc  # newest first
multica issue list --output json --fields=id,title,status,priority  # narrow the JSON payload
multica issue list --output json --resolve-properties  # property names beside the ids
```

Без `--status` команда `issue list` скрывает `cancelled` и пользовательские статусы категории `closed`, сохраняя `done`. Включите через `--include-closed` либо явно задайте `--status`, например `--status cancelled`.

Таблица показывает маршрутный `KEY`, например `MUL-123`. Копируйте его в `issue get`, `issue comment list`, `issue status`, `--parent`. `--full-id` нужен для полных UUID. Фильтры: `--status`, `--include-closed`, `--priority`, `--assignee` / `--assignee-id`, `--project`, `--blocked` — только ожидающие незавершённых ручных блокировок или ранних этапов, `--metadata`, `--property`; страницы — `--limit`, `--offset`. При совпадающих именах используйте однозначный `--assignee-id <uuid>`.

Если сервер не может посчитать задачи, запрос падает с `failed to count issues`, не подменяя общее число размером страницы. Поля успешного ответа прежние. Вместо частично доступной страницы вызывающий получает явный сбой для повтора.

`--fields` только для JSON оставляет выбранные верхние ключи, например `--fields=id,title,status,priority`. Без него возвращается полный объект, как до появления флага. Фильтрация клиентская после получения полного ответа: уменьшает вывод и контекст агента, не сеть и работу сервера. Имена — настоящие ключи API, не заголовки таблицы: `assignee_type`/`assignee_id`, а не одно `assignee`. Неизвестное имя сразу отклоняется со списком допустимых, не пропускается молча. На `--output table` не действует.

По умолчанию порядок доски: `position` по возрастанию. `--sort` выбирает `position`, `title`, `created_at`, `start_date`, `due_date`, `priority` или пользовательское `property:<name-or-id>`. Для выбора используется порядок вариантов, отсутствие свойства ставится в конец. `--direction asc|desc` меняет направление. `position` всегда возрастает как ручной порядок, поэтому `--direction` отклоняется при `--sort` со значением `position` или без него. Используйте только с `title`, `created_at`, `start_date`, `due_date`, `priority`, `property:`.

Один вызов даёт страницу. `--limit` — 1–100, сервер возвращает максимум 100; `--offset` — число пропущенных задач. Иной лимит или отрицательный offset отклоняется без ограничения значения. В таблице stderr сообщает о странице большого списка: `Showing 1-50 of 2706 issues. Next page: --offset 50`. Строка появляется при истинном JSON `has_more` ниже или положительном `--offset`, иначе отсутствует. Если общему числу нельзя доверять, `of N` убирается: `Showing issues 1-100. Next page: --offset 100`.

JSON с `--output json` содержит `total`, `limit`, `offset`, `has_more`. `limit` и `offset` повторяют запрос: `limit` постоянен при обходе, `offset` соответствует переданному. Размер страницы — `issues | length`, на него увеличивайте `--offset`: для полной равен `limit`, для короткой остаётся правильным. Пустая всегда имеет `has_more: false`. Одного `total` недостаточно для завершения: при ошибке подсчёта сервер сообщает размер страницы, а новый бэкенд может убрать поле. Поэтому полная страница имеет `has_more: true`, если `total` отсутствует или не больше страницы. Точное заполнение одной страницы требует лишнего пустого запроса; иначе обход завершался бы на первой при сбое подсчёта. Для всего списка сортируйте `created_at` через `--sort created_at --direction asc`: стандартный `position` меняется перетаскиванием и статусами, сдвигая страницы. `created_at` стабилизирует их, но offset-обход не даёт согласованный снимок при параллельной записи.

`--metadata key=value`, повторяемый с AND, фильтрует метаданные задач. Значение разбирается как JSON: `true`/`false` — bool, числа — числа, остальное — строки. `'"42"'` принудительно задаёт строку вместо числа:

```bash
multica issue list --metadata pipeline_status=waiting_review
multica issue list --metadata pr_number=482 --metadata is_blocked=true
```

`--property "Name=Value"`, повторяемый по одному элементу на флаг, фильтрует свойства. Имена и варианты выбора разрешаются в ID без учёта регистра. Повтор одного свойства объединяет элементы через ИЛИ, разные свойства должны совпасть все. Значения — имена или ID вариантов выбора, `true`/`false` для флажка, имя, почта или ID участника, либо сохранённые `text`, `url`, `number`, `date` в `YYYY-MM-DD`. `__none__` выбирает незаданные:

```bash
multica issue list --property "Impact=High" --property "Impact=Medium"
multica issue list --property "Impact=__none__" --status in_review
multica issue list --property "Score=42" --property "Ship Date=2026-08-28"
```

Сравнения задаются тем же флагом. `number` принимает `>`, `>=`, `<`, `<=`; `date` — строгое `>` после и `<` до; `text`, `url` — `~=` для вхождения без учёта регистра с буквальным совпадением введённого. Заключайте флаг в кавычки от перенаправления оболочки через `<` и `>`:

```bash
multica issue list --property "Score>=3" --property "Impact=High"
multica issue list --property "Ship Date<2026-09-01" --status todo
multica issue list --property "Notes~=follow up"
```

Неподдерживаемое типом сравнение отклоняется с его именем. Также отклоняется `!=`, поскольку сервер не имеет фильтра неравенства, и `>=`, `<=` для даты: доступны только строгие формы, указанные в ошибке. Повтор свойства объединяет ИЛИ, поэтому `"Score>1"` и `"Score<10"` не задают диапазон. Имя свойства с `=`, `<`, `>`, `!`, `~` нужно передавать UUID.

В JSON `properties` отображает ID определения в значение: ID варианта `select`, список для `multi_select`, ссылка `member:<uuid>` для участников, иначе само значение. `--resolve-properties` заменяет отображение строками `issue property list` в порядке каталога, по одной на заданное: `property_id`, `name`, `type`, сохранённое `value`, читаемый `display`, `display_values` с именами элементов `multi_select` или `multi_actor`, `archived` для архивного определения. Архивные продолжают разрешаться, поскольку значения остаются в задаче. Исчезнувший вариант или покинувший пространство участник сохраняет исходный ID в `display`. Флаг добавляет максимум два запроса: каталог, общий с `--property` и `--sort property:`, и участников, запрашиваемых только для фильтра `--property` по участнику либо соответствующего значения страницы, общих для обоих случаев. Любой сбой запроса останавливает команду вместо печати ID. В JSON сочетание с `--fields` требует сохранённого `properties`; список `--fields` без него отклоняется, чтобы не разрешать удаляемый ключ. На `--output table` флаг не влияет: он и `--fields` игнорируются без ошибки.

```bash
multica issue list --output json --resolve-properties | jq '.issues[] | {identifier, properties: [.properties[]? | {name, display}]}'
```

<a id="get-issue"></a>

### Просмотр задачи

```bash
multica issue get <id>
multica issue get <id> --output json
multica issue get <id> --resolve-properties   # property names beside the ids, as in issue list
```

<a id="create-issue"></a>

### Создание задачи

```bash
multica issue create --title "Fix login bug" --description "..." --priority high --assignee "Lambda"
multica issue create --title "Fix login bug" --assignee-id 5fb87ac7-23b5-4a7a-81fa-ed295a54545d
multica issue create --title "Ship release" --assignee "Lambda" --status todo --blocked-by MUL-101 --blocked-by MUL-102
```

Флаги: обязательный `--title`, `--description` / `--description-stdin` / `--description-file`, `--status`, `--priority`, `--assignee` / `--assignee-id`, `--parent`, `--stage`, повторяемый `--blocked-by` с ключом или UUID ожидаемой до старта задачи, `--project`, `--start-date`, `--due-date`, повторяемые `--attachment`, `--property`, затем `--allow-duplicate`, `--pr-auto-complete`. Для скриптов с ID из `multica workspace member list --output json` / `multica agent list --output json` используйте `--assignee-id <uuid>`, несовместимый с `--assignee`.

При незавершённых блокировках `--blocked-by` или соседях ранних `--stage` одного родителя создание, назначение и смена статуса не запускают агента до перехода всех в `done` или `closed`, включая `cancelled`, либо удаления связей. После разблокировки задача вне `backlog` начинает работу или уведомляет участника. Задача в `backlog` ждёт выхода из `backlog`. `issue get --output json` включает `blocked_by` с `via: "manual"` или `"stage"`, `blocked_count`, `blocking` — ожидающие эту задачи. Прямые @-упоминания и ответы комментариев запускаются и при блокировках.

<a id="update-issue"></a>

### Обновление задачи

```bash
multica issue update <id> --title "New title" --priority urgent
multica issue update <id> --position 4.5
multica issue update <id> --attachment revised.png
multica issue update <id> --blocked-by MUL-101 --remove-blocked-by MUL-99
multica issue update <id> --description-file ./desc.md --description-base-revision <rev>
multica issue edit-description <id> --old "Status: draft" --new "Status: ready"
```

`--position` задаёт числовой порядок внутри колонки, меньший раньше. Для относительных перемещений проще `issue reorder`, вычисляющий значение.

Повторяемые `--blocked-by` и `--remove-blocked-by` с ключом или UUID добавляют и удаляют ручные блокировки. Этапные следуют `--stage`, `--parent` и не удаляются `--remove-blocked-by`.

`--attachment` загружает файл и добавляет Markdown-ссылку в конец описания; повторяйте для нескольких. Для замены изображения также уберите старую ссылку через `multica issue edit-description <id> --old <old reference> --new ""`.

`--description-base-revision` принимает `description_revision` из `multica issue get` и отклоняет устаревшую перезапись HTTP 409 при изменившемся описании.

Часть описания меняет `multica issue edit-description <id>` с `--old` / `--old-file` и `--new` / `--new-file`. `--replace-all` меняет все совпадения; иначе `--old` должен встретиться ровно один раз.

<a id="delete-issue"></a>

### Удаление задачи

```bash
multica issue delete <id>                 # prompts before deleting
multica issue delete <id> --yes           # no prompt
multica issue delete MUL-101 MUL-102 --yes --output json
```

Удаление необратимо: убирает комментарии и вложения, отменяет работающие запуски, завершает связанные автопилоты сбоем, очищает отметки дубликатов на задачу и отвязывает подзадачи без удаления.

Принимаются ключи или полные UUID. Все читаются до подтверждения, включая полные: неизвестная, устаревшая или невидимая задача прерывает всю команду вместо частичного пакета. Несколько ID отправляются одной операцией с общей проверкой прав.

`--yes` пропускает подтверждение. Иначе читается stdin; закрытие без ответа в неинтерактивном вызове даёт ошибку без удаления, `n` отклоняет и ничего не удаляет.

С `--output json` один ID печатает `{"id": "<uuid>", "deleted": true}`, несколько — `{"ids": ["<uuid>", ...], "deleted": true}`, всегда с каноническими UUID независимо от ввода. При частичном удалении сервером выводится `{"ids": ["<uuid>", ...], "deleted": false, "deleted_count": N}` и ненулевой код.

<a id="reorder-issue"></a>

### Порядок задачи

Перемещение внутри текущей колонки вычисляет порядок так же, как перетаскивание доски, поэтому CLI и интерфейс согласованы.

```bash
multica issue reorder <id> --top              # top of its status column
multica issue reorder <id> --bottom           # bottom of its status column
multica issue reorder <id> --before <other>   # directly above another issue in the same column
multica issue reorder <id> --after  <other>   # directly below another issue in the same column
```

Выберите ровно один `--top`, `--bottom`, `--before`, `--after`. `--before` / `--after` должны указывать задачу той же колонки. Для другой сначала `issue status`, затем перемещение внутри новой.

Перед вычислением читается колонка в пределах проекта. Со старым сервером без общего числа или с размером страницы вместо него обход продолжается до пустой, не доверяя числу. Возможен один лишний запрос. Сбой страницы, некорректная или повторная задача прерывают до записи позиции. Это не даёт согласованного снимка при параллельных изменениях.
<a id="assign-issue"></a>

### Назначение задачи

```bash
multica issue assign <id> --to "Lambda"
multica issue assign <id> --to-id 5fb87ac7-23b5-4a7a-81fa-ed295a54545d
multica issue assign <id> --unassign
```

Для назначения по каноническому UUID передайте `--to-id <uuid>`; он несовместим с `--to` и удобен при совпадающих именах участников и агентов.

<a id="change-status"></a>

### Смена статуса

```bash
multica issue status <id> in_progress
```

Встроенные статусы: `backlog`, `todo`, `in_progress`, `in_review`, `done`, `blocked`, `cancelled`. Пространство может дополнять их пользовательскими статусами. Ключи показаны в настройках статусов задач; при неизвестном значении возвращается полный список.

Чтобы отменить задачу как дубликат и показать её у оригинала, задайте соответствующую отметку:

```bash
multica issue status <id> cancelled --duplicate-of <original>
```

`--duplicate-of` принимает ключ задачи или полный UUID и требует статус `cancelled`. `issue update <id> --duplicate-of <original>` делает то же, но несовместим с изменениями описания и вложений. Переход в любой другой статус снимает отметку.

<a id="comments"></a>

### Комментарии

```bash
# List comments — flat timeline, chronological. Hard cap of 2000 rows; on
# long-running issues prefer one of the thread-aware reads below to keep
# context windows tight.
multica issue comment list <issue-id>

# Single thread (root + every descendant). Anchor may be the root itself
# or any reply inside the thread — the server walks up to the root.
multica issue comment list <issue-id> --thread <comment-id>

# Single thread, capped to the N most recent replies. The thread root is
# always included (even with --tail 0), so an agent landing on a long
# thread keeps the "what is this about" context without dragging hundreds
# of replies into its prompt.
multica issue comment list <issue-id> --thread <comment-id> --tail 30

# Scroll older replies inside the same thread. --before / --before-id are
# the reply cursor that the previous response emitted on stderr as
# `Next reply cursor: --before <ts> --before-id <reply-id>`.
multica issue comment list <issue-id> --thread <comment-id> --tail 30 \
    --before <ts> --before-id <reply-id>

# Most recently active threads (root + every descendant), grouped by
# thread. Returns N complete conversational arcs, oldest-active first so
# the freshest thread sits closest to "now" in an agent prompt.
multica issue comment list <issue-id> --recent 10

# Scroll older threads. Under --recent, --before / --before-id are a
# THREAD cursor (thread last_activity_at + root id), emitted on stderr as
# `Next thread cursor: --before <ts> --before-id <root-id>`.
multica issue comment list <issue-id> --recent 10 \
    --before <ts> --before-id <root-id>

# Incremental polling. Combines with --thread or --recent; filters out
# replies created on or before <ts> from the page (the thread root is
# exempt so the agent always gets context).
multica issue comment list <issue-id> --thread <comment-id> --tail 30 \
    --since <RFC3339-timestamp>

# Add a comment (at most 65,536 characters; attach longer content with --attachment)
multica issue comment add <issue-id> --content "Looks good, merging now"

# Reply to a specific comment
multica issue comment add <issue-id> --parent <comment-id> --content "Thanks!"

# Add the comment to an agent's running turn instead of queueing a
# follow-up run (--steer is repeatable; --steer-active picks every running
# agent you may steer). You may steer an agent exactly when your comment could
# start it; an agent never steers itself and adds at most 3 messages to one
# run. Prints per run whether it was steered.
multica issue comment add <issue-id> --content-file note.md --steer <run-id>

# Supply an explicit idempotency key so retrying after a timeout or lost
# connection returns the already-saved comment instead of posting twice.
# Inside an agent run, the CLI derives this key automatically from the run,
# issue, parent, content, steer flags, and attachments.
multica issue comment add <issue-id> --content-file note.md --idempotency-key <key>

# Pin or unpin a comment and check pinned_comments in the JSON response
multica issue comment pin <comment-id>
multica issue get <issue-id> --output json
multica issue comment unpin <comment-id>

# Delete a comment
multica issue comment delete <comment-id>
```

Обычный `@Name` в тексте комментария не уведомляет участника и не запускает агента. `issue comment add` предупреждает в stderr без разрешения имён, изменения комментария или завершения команды с ошибкой. Для упоминания используйте каноническую ссылку: `[@Name](mention://member/<id>)`, `[@Name](mention://agent/<id>)` или `[@Name](mention://squad/<id>)`. Диагностика исключает фрагменты кода, ссылки, адреса почты и обозначения пакетов или путей. Если каноническое упоминание `@agent` или `@squad` не может запустить агента, например из-за прав или маршрутизации, комментарий сохраняется, а CLI выводит в stderr `Mention not triggered: <type> <id> was blocked (<reason_code>).`.

**Смысл `--before` / `--before-id` зависит от режима пагинации**: один флаг намеренно имеет разную область действия.

| Режим | Что обходит курсор | Метка stderr |
| --- | --- | --- |
| `--recent N` | Более старые *ветки* (last_activity_at, root_id) | `Next thread cursor` |
| `--thread <id> --tail N` | Более старые *ответы* этой ветки (created_at, id) | `Next reply cursor` |

Вне этих двух режимов (`--thread` без `--tail` либо без `--thread` и без `--recent`) флаги курсора отклоняются, чтобы не игнорировать их молча. Сервер возвращает заголовки курсора (`X-Multica-Next-Before` / `X-Multica-Next-Before-Id`) только при наличии более старой страницы. При точном совпадении границы, например `--tail 3` для ветки ровно с тремя ответами, курсор намеренно отсутствует, завершая обход.

При сочетании `--since` с `--recent` или `--thread --tail` сервер также убирает курсор, если его целевая запись старше `since`. Следующие страницы содержат строго более старые строки и тоже не удовлетворяют `> since`. Курсор в таком случае возвращал бы страницы только с корневыми комментариями до начала ветки или задачи. Инкрементальный опрос останавливается на первой странице, где целевая запись курсора старше временной границы.

<a id="metadata"></a>

### Метаданные

Метаданные задачи — небольшое отображение ключей в значения, где агенты хранят состояние процесса: номер PR, статус конвейера, waiting_on и другие данные. Ключи соответствуют `^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`; значения — примитивы: строка, число или bool. На задачу допускается не более 50 ключей и 8 КБ общего объёма.

Сохраняйте значение только тогда, когда оно существенно для задачи И его, вероятно, прочитают следующие запуски этой задачи: URL PR, URL развёртывания, причина блокировки. Большинство запусков не добавляет ключей — это ожидаемо. Не сохраняйте служебный учёт среды выполнения вроде `attempts`, заметки одного исследования, большие журналы, секреты и токены, копии описания или комментариев. Полный список нежелательных примеров приведён в системных инструкциях среды выполнения агента.

```bash
# List every key on an issue
multica issue metadata list <issue-id>

# Read a single key
multica issue metadata get <issue-id> --key pipeline_status

# Write a single key — value auto-typed (true/false → bool, numbers → number, else string)
multica issue metadata set <issue-id> --key pipeline_status --value waiting_review
multica issue metadata set <issue-id> --key pr_number --value 482
multica issue metadata set <issue-id> --key is_blocked --value true

# Force a specific type when sniffing would pick the wrong one
multica issue metadata set <issue-id> --key code --value 42 --type string

# Remove a key
multica issue metadata delete <issue-id> --key pipeline_status
```

Каждая запись атомарно меняет один ключ: параллельные агенты, записывающие разные ключи, не теряют изменения друг друга. Для поиска используйте `multica issue list --metadata key=value` из раздела о списке задач выше.

<a id="subscribers"></a>

### Подписчики

```bash
# List subscribers of an issue
multica issue subscriber list <issue-id>

# Subscribe yourself to an issue
multica issue subscriber add <issue-id>

# Subscribe another member or agent by name
multica issue subscriber add <issue-id> --user "Lambda"

# Unsubscribe yourself
multica issue subscriber remove <issue-id>

# Unsubscribe another member or agent
multica issue subscriber remove <issue-id> --user "Lambda"
```

Подписчики получают уведомления об активности задачи: новых комментариях, смене статуса и других событиях. Без `--user` команда действует от имени вызывающего пользователя.

<a id="execution-history"></a>

### История выполнения

```bash
# List all execution runs for an issue
multica issue runs <issue-id>
multica issue runs <issue-id> --full-id
multica issue runs <issue-id> --output json

# Only work in flight (queued / dispatched / running / waiting_local_directory)
multica issue runs <issue-id> --active --output json

# ...and across the sub-issue family: the issue's parent (or itself, when it has
# no parent) plus every child of that parent, each row labelled with its issue.
# Answers "is another agent already working next to me?" before you start
# overlapping code or PR work. Advisory only — it reserves nothing.
#
# Returns a compact per-run row — task_id, issue_id, issue_identifier,
# issue_title, agent_id, status, created_at, started_at — not the full
# execution-log record. Follow a task_id with `issue run-messages` for detail.
#
# Ordered running-first, newest-first within a status, capped at 20 rows. When
# the cap truncates the answer the server sets X-Active-Runs-Truncated and the
# CLI warns on stderr, so a short list is never mistaken for a complete one.
multica issue runs <issue-id> --siblings --output json

# View messages for a specific execution run
multica issue run-messages <task-id>
multica issue run-messages <short-task-id> --issue <issue-id>
multica issue run-messages <task-id> --output json

# Incremental fetch (only messages after a given sequence number)
multica issue run-messages <task-id> --since 42 --output json

# Aggregated token usage for an issue (sum across all its task runs)
multica issue usage <issue-id>
multica issue usage <issue-id> --output json
```

Команда `usage` возвращает суммарное потребление токенов по всем запускам задачи: входные, выходные, чтение и запись кэша, а также число запусков (`task_count`). Она вызывает `GET /api/issues/<id>/usage` и показывает те же данные, что страница задачи. Для средств расчёта стоимости и учёта используйте `--output json`.

Команда `runs` показывает прошлые и текущие выполнения задачи, включая работающие. В таблице по умолчанию выводятся короткие префиксы UUID запусков; `--full-id` показывает канонические UUID. Команда `run-messages` принимает полные UUID напрямую. Для скопированных коротких префиксов требуется `--issue <issue-id>`, ограничивающий поиск запусками одной задачи. Команда показывает подробный журнал одного запуска: вызовы инструментов, рассуждения, текст и ошибки. Для эффективного опроса работающих запусков используйте `--since`.

<a id="inbox-reminders"></a>

## Напоминания во входящих

По ключу или UUID можно отложить любую видимую задачу, даже без уведомлений во входящих. Тогда Multica создаёт отдельное напоминание.

```bash
multica inbox snooze --issue MUL-123 --until tomorrow
multica inbox list --snoozed
```

`tomorrow` означает 9:00 по местному времени. Для немедленного возврата задачи выполните `multica inbox unsnooze --issue MUL-123`. Добавьте `--discard`, чтобы отменить отдельное напоминание. Остальные отложенные уведомления задачи всё равно вернутся во входящие.

<a id="projects"></a>

## Проекты

Проекты объединяют связанные задачи: спринт, эпик или направление работы. Каждый проект принадлежит рабочему пространству и может иметь руководителя — участника или агента.

<a id="list-projects"></a>

### Список проектов

```bash
multica project list
multica project list --status in_progress
multica project list --output json
multica project list --archived
```

Фильтры и параметры: `--status`, `--priority`, `--lead` (повторяемый либо со значениями через запятую; `--lead` принимает имя участника или агента, `me` или `none`), `--search`, `--archived` (только архивные проекты, по умолчанию скрытые), `--sort` (`name`, `priority`, `status`, `progress`, `start_date`, `due_date`, стандартный `created_at` либо `last_activity_at`), `--direction` (`asc` или `desc`), `--limit` (`1`–`200`), `--offset` и `--full-id`.

<a id="get-project"></a>

### Просмотр проекта

```bash
multica project get <id>
multica project get <id> --output json
```

Ответ содержит `progress`: `scope` учитывает все задачи, кроме отменённых, `completed` — завершённые, а начатые `started` отслеживаются, но не увеличивают `percent`. В таблице это колонка PROGRESS (`5/11 (45%)`).

<a id="project-overview"></a>

### Обзор проекта

```bash
multica project overview <id>                  # JSON by default
multica project overview <id> --output table
```

Одним запросом возвращает всё содержимое страницы проекта:
`{"project": ..., "progress": ..., "resources": [...], "working_agents": [...], "activity": [...]}`.
`working_agents` перечисляет агентов, прямо сейчас выполняющих задачи проекта, с ID задач. `activity` содержит 10 последних записей `multica project activity`. Новые разделы добавляются как новые ключи верхнего уровня.

<a id="project-progress"></a>

### Прогресс проекта

```bash
multica project progress <id>                  # summary and forecast
multica project progress <id> --history        # weekly scope / started / completed
multica project progress <id> --by assignee    # per-assignee breakdown
multica project progress <id> --by label       # per-label breakdown
multica project progress <id> --output json    # everything above
```

Прогноз даты завершения рассчитывается по темпу завершения за последние четыре недели. Он отсутствует, если история короче недели или недавно ничего не завершалось.

<a id="project-activity"></a>

### Активность проекта

```bash
multica project activity <id>                          # newest 30, table by default
multica project activity <id> --limit 100 --output json
multica project activity <id> --before <next_cursor>   # older entries
```

Изменения задач проекта, от новых к старым: создание, статус, исполнитель, приоритет, даты начала и завершения, название и отметка дубликата. Запись указывает задачу (`issue_identifier`, `issue_title`, `issue_status`), автора действия и `details` изменения. JSON содержит `next_cursor` до последней страницы.

<a id="create-project"></a>

### Создание проекта

```bash
multica project create --title "2026 Week 16 Sprint" --icon "🏃" --lead "Lambda"
```

Флаги: обязательный `--title`, `--description`, `--status`, `--icon`, `--lead`, `--workflow` (UUID, уникальный префикс ID, точное имя либо `default`; отсутствие или `default` выбирает процесс пространства, неверная или неоднозначная ссылка отклоняется до создания), `--start-date`, `--due-date`, `--repo` (повторяемый URL `github_repo`), `--visibility` (стандартный `workspace` либо `private`), `--member` (повторяемый с `--visibility private`; имя, почта или ID пользователя). Даты — календарные дни в формате `YYYY-MM-DD`.

<a id="update-project"></a>

### Обновление проекта

```bash
multica project update <id> --title "New title" --status in_progress
multica project update <id> --lead "Lambda"
multica project update <id> --due-date 2026-04-15
```

Флаги: `--title`, `--description`, `--status`, `--icon`, `--lead`, `--start-date`, `--due-date`, `--visibility` (`workspace` или `private`), `--member` (повторяемый с `--visibility private`; добавляет участников как при переходе в приватный режим, так и для уже приватного проекта). Для очистки даты передайте пустую строку, например `--start-date ""`.

<a id="change-status-1"></a>

### Смена статуса

```bash
multica project status <id> in_progress
```

Допустимые статусы: `planned`, `in_progress`, `paused`, `completed`, `cancelled`.

<a id="archive-and-restore"></a>

### Архивирование и восстановление

```bash
multica project archive <id>
multica project restore <id>
```

Архивирование скрывает проект в списках и полях выбора и запрещает создавать в нём задачи (HTTP 409 `project_archived`). Существующие задачи можно редактировать. Активные автопилоты, создающие задачи проекта, приостанавливаются; восстановление не возобновляет их. Архивирование не зависит от статуса.

<a id="delete-project"></a>

### Удаление проекта

```bash
multica project delete <id>
```

<a id="associating-issues-with-projects"></a>

### Связь задач с проектами

Флаг `--project` в `issue create` / `issue update` связывает задачу с проектом, а в `issue list` / `issue search` фильтрует по проекту:

```bash
multica issue create --title "Login bug" --project <project-id>
multica issue update <issue-id> --project <project-id>
multica issue list --project <project-id>
multica issue search "Login" --project <project-id>
```

<a id="setup"></a>

## Первоначальная настройка

```bash
# One-command setup for Multica Cloud: configure, authenticate, and start the daemon
multica setup

# For local self-hosted deployments
multica setup self-host

# Custom ports
multica setup self-host --port 9090 --frontend-port 4000

# On-premise with custom domains
multica setup self-host --server-url https://api.example.com --app-url https://app.example.com
```

Добавьте `--remote` к `multica setup` или `multica setup self-host` для [удалённого входа](#remote-login-no-browser-on-this-machine). Браузер должен иметь доступ к веб-приложению.

`setup self-host` сначала использует `--server-url` и `--app-url`, затем `MULTICA_SERVER_URL` и `MULTICA_APP_URL`, затем сохранённые адреса профиля. Явные `--port` и `--frontend-port` исключают соответствующий сохранённый адрес. При локальной настройке резервные порты — 8080 и 3000. Если сервер удалённый и адрес веб-приложения отсутствует, CLI запрашивает его.

<a id="configuration-1"></a>

## Конфигурация

<a id="view-config"></a>

### Просмотр конфигурации

```bash
multica config show
```

Показывает путь к файлу конфигурации, URL сервера и приложения, рабочее пространство по умолчанию.

<a id="set-values"></a>

### Установка значений

```bash
multica config set server_url https://api.example.com
multica config set app_url https://app.example.com
multica config set workspace_id <workspace-id>

# Persist daemon log level and rotation settings per profile
multica config set log_level info
multica config set daemon_log_max_size_mb 50
multica config set daemon_log_max_backups 10
multica config set daemon_log_max_age_days 14
```

`config set workspace_id <id>` — низкоуровневый интерфейс: записывает значение без проверки существования пространства и доступа. Для повседневного переключения используйте `multica workspace switch <id|slug>`, проверяющий оба условия до сохранения.

Ключи профиля демона (`device_name`, `runtime_name`, `workspaces_root`, `max_concurrent_tasks`, `poll_interval`, `ws_claim_poll_interval`, `heartbeat_interval`, `log_level`, `daemon_log_max_size_mb`, `daemon_log_max_backups`, `daemon_log_max_age_days`, `agent_timeout`, `agent_idle_watchdog`, `agent_tool_watchdog`, `codex_semantic_inactivity_timeout`, `codex_handshake_timeout`, `disable_auto_update`, `auto_update_check_interval`, `disable_auto_reload`) читаются при запуске. Передайте `""` для сброса сохранённого значения. Приоритет: `--flag`, переменная окружения (`MULTICA_*` или `LOG_LEVEL`), `config.json`, встроенное значение.

`disable_tls_mlkem` (`true` / `false`) действует на все команды CLI и демон, включая автозапуск при входе, для сетей, отбрасывающих большие постквантовые TLS-рукопожатия. Значение `true` применяет `GODEBUG=tlsmlkem=0`, если `GODEBUG` ещё не задаёт `tlsmlkem`.

<a id="autopilot-commands"></a>

## Команды автопилотов

Автопилоты автоматизируют действия по расписанию или событию и отправляют задачи агентам: создают задачу либо напрямую запускают агента.

<a id="list-autopilots"></a>

### Список автопилотов

```bash
multica autopilot list
multica autopilot list --full-id
multica autopilot list --status active --output json
```

ID в таблице — короткие префиксы UUID. Следующие команды принимают скопированные префиксы, уникальные в текущем пространстве. `--full-id` выводит канонические UUID.

<a id="get-autopilot-details"></a>

### Подробности автопилота

```bash
multica autopilot get <id>
multica autopilot get <id> --output json   # includes triggers
```

В JSON `triggers` — **ключ верхнего уровня рядом с `autopilot`**, а не внутри него. Ответ: `{"autopilot": {...}, "triggers": [...], "collaborators": [...]}`. Получайте ID триггеров через `jq '.triggers[].id'` либо `autopilot trigger-list`, описанный ниже. Таблица показывает только поля самого автопилота, без триггеров.

<a id="create--update--delete"></a>

### Создание, обновление и удаление

```bash
multica autopilot create \
  --title "Nightly bug triage" \
  --description "Scan todo issues and prioritize." \
  --agent "Lambda" \
  --mode create_issue \
  --subscriber "Alice"

multica autopilot create \
  --title "Weekly dependency audit" \
  --description "Audit dependencies for security updates." \
  --squad "Backend Squad" \
  --mode create_issue

multica autopilot update <id> --status paused
multica autopilot update <id> --squad-id <squad-uuid>
multica autopilot update <id> --description "New prompt"
multica autopilot update <id> --subscriber "Alice" --subscriber "Bob"
multica autopilot update <id> --clear-subscribers
multica autopilot delete <id>
```

`--mode` принимает `create_issue` (при каждом запуске создаёт задачу и назначает агенту) либо `run_only` (ставит выполнение агента в очередь без задачи). `--agent` принимает имя или UUID.

Для назначения команды агентов используйте `--squad` (имя или ID) либо `--squad-id` (канонический UUID). Запуск получает лидер, а в режиме `create_issue` созданная задача назначается команде. `--agent`, `--squad` и `--squad-id` взаимоисключающие; `create` требует один из них. При `update` они меняют исполнителя, отправляя `assignee_type` с `assignee_id`. Обновление без этих флагов сохраняет исполнителя. Таблица помечает его типом, например `squad:Backend Squad`.

`--subscriber` принимает имя участника пространства или ID пользователя и допускает повторение. При обновлении заменяет шаблон подписчиков автопилота. Подписчики получают уведомления во входящих о задачах автопилота `create_issue`. `--clear-subscribers` удаляет всех подписчиков автопилота.

<a id="manual-trigger"></a>

### Ручной запуск

```bash
multica autopilot trigger <id>            # Fires the autopilot once, returns the run
```

Команда завершается ненулевым кодом, если запуск фактически не начался (`issue_created` или `running`). При `skipped`, например из-за отключённой среды выполнения или уже работающего дубликата, CLI печатает `failure_reason` и `reason_code` в stderr. С `--output json` сначала выводит полный запуск в stdout.

При вызове агентом внутри задачи либо через A2A права проверяются для человека, от имени которого выполняется запуск, а не владельца компьютера. Этому человеку нужны те же права записи, что для самостоятельного запуска автопилота. Проверяются только они: владельцу компьютера достаточно членства в пространстве, отдельный доступ к автопилоту не нужен. Запуск без инициатора не может вызвать автопилот и сообщает эту причину вместо общей ошибки.

<a id="run-history"></a>

### История запусков

```bash
multica autopilot runs <id>
multica autopilot runs <id> --limit 50 --output json
```

<a id="webhook-deliveries"></a>

### Доставки вебхуков

```bash
multica autopilot deliveries <id>
multica autopilot deliveries <id> --limit 50 --output json
```

Все запросы вебхука, полученные автопилотом, от новых к старым, включая `ignored`, не создавшие запуск и потому отсутствующие в `runs`. Таблица показывает `REASON` (`reason_code`) и `ERROR`. `--output json` также содержит `payload_condition_failure`: условие, отклонившее доставку `payload_filtered`, и проверенное значение полезной нагрузки.

<a id="schedule-triggers"></a>

### Триггеры расписания

```bash
multica autopilot trigger-list <autopilot-id>              # ids, kind, schedule, next run
multica autopilot trigger-list <autopilot-id> --full-id    # canonical UUIDs
multica autopilot trigger-add <autopilot-id> --cron "0 9 * * 1-5" --timezone "America/New_York"
multica autopilot trigger-update <autopilot-id> <trigger-id> --enabled=false
multica autopilot trigger-delete <autopilot-id> <trigger-id>
```

`trigger-list` позволяет получить `<trigger-id>` для `trigger-update`, `trigger-delete` и `trigger-rotate-url`. Как ID автопилота, ID триггера можно передать коротким префиксом, уникальным внутри автопилота. `--full-id` выводит канонические UUID. Учётные данные вебхука скрыты в этом выводе; для просмотра используйте `autopilot get <id> --output json --show-secrets`.

CLI предоставляет триггеры `schedule` на основе cron через `trigger-add`, а `webhook` — через `trigger-add --kind webhook` и `trigger-rotate-url`. Модель данных также определяет тип `api`, который здесь недоступен.

<a id="webhook-event-action-and-payload-filters"></a>

### Фильтры событий, действий и полезной нагрузки вебхука

JSON-файл позволяет задать те же фильтры событий, действий и необязательные `conditions` по полям полезной нагрузки, что веб-интерфейс:

```json
[
  {"event": "pull_request_review", "actions": ["submitted"]},
  {
    "event": "pull_request",
    "conditions": [
      {"path": "pull_request.draft", "op": "equals", "value": false},
      {"path": "pull_request.base.ref", "op": "equals", "value": "main"}
    ]
  },
  {"event": "push"}
]
```

Сохраните массив в `filters.json`, затем создайте или обновите триггер вебхука:

```bash
multica autopilot trigger-add <autopilot-id> --kind webhook --event-filters-file filters.json
multica autopilot trigger-update <autopilot-id> <trigger-id> --event-filters-file filters.json
multica autopilot get <autopilot-id> --output json
```

Событие без `actions` либо с пустым массивом действий принимает любое действие этого события. Каждая строка поддерживает до 20 `conditions` полезной нагрузки: путь поля до 256 символов, список `in` до 100 значений. Операторы и правила сопоставления совпадают с приложением. Фильтры действуют только для вебхуков; триггеры расписания отклоняют их. Сервер проверяет фильтры по тем же правилам, что данные веб-интерфейса.

Отсутствие `--event-filters-file` при обновлении сохраняет фильтры. Для замены требуется непустой массив; `null`, пустой массив, неизвестные поля и некорректные файлы отклоняются. Для явного удаления фильтров и приёма всех событий:

```bash
multica autopilot trigger-update <autopilot-id> <trigger-id> --clear-event-filters
```

`--clear-event-filters` несовместим с `--event-filters-file`. Создание без файла фильтров принимает все события.

<a id="squads"></a>

## Команды агентов

Управляйте командами агентов, режимами передачи работы, составом участников и сгенерированными инструкциями участников:

```bash
# List and inspect squads (get shows the current handoff mode)
multica squad list
multica squad get <squad-id>

# Create and configure a squad
multica squad create --name "Product Delivery" --leader <agent-name-or-id>
multica squad update <squad-id> --handoff-mode direct
multica squad update <squad-id> --instructions "Route DB tasks to Alice and UI to Bob."

# Manage members
multica squad member list <squad-id>
multica squad member add <squad-id> --member-id <agent-or-member-id> --type agent --role "Owns frontend"
multica squad member set-role <squad-id> --member-id <agent-or-member-id> --role "Owns backend and migrations"
multica squad member remove <squad-id> --member-id <agent-or-member-id>

# Preview the squad context each agent member receives (requires squad manage permission)
multica squad briefs <squad-id>
multica squad briefs <squad-id> --agent <agent-name-or-id>

# Record a leader evaluation on an issue
multica squad activity <issue-id> action --reason "Delegated implementation to Frontend Agent"

# Archive a squad (transfers active issues, autopilots, and workflow steps to the former leader)
multica squad delete <squad-id>
```

Флаги типа участника по умолчанию задают `agent`. Для человека передайте `--type member` в `squad member add` / `remove` либо `--member-type member` в `squad member set-role`.

`--handoff-mode` принимает `leader` (по умолчанию: ответ участника возвращается лидеру, кроме упоминания агента или команды через `@`, тогда запускается упомянутый) либо `direct` (участники передают работу следующему через прямое упоминание `@`, не пробуждая лидера). В прямом режиме фиксированные ограничения возвращают задачу лидеру после трёх циклов обмена, 20 передач между участниками за 24 часа, сбоя запуска участника либо ответа без следующего исполнителя.

<a id="quick-actions"></a>

## Быстрые действия

Управляйте сохранёнными быстрыми действиями и запускайте их из CLI. Это повторно используемые запросы с необязательным агентом или командой агентов:

```bash
# List active quick actions (add --include-archived to include archived ones)
multica quick-action list
multica quick-action list --include-archived --full-id --output json

# Inspect one action by UUID, unique UUID prefix, or exact name (case-insensitive)
multica quick-action get "Code Review"

# Create a quick action (--visibility defaults to private; omit --agent/--squad for targetless)
multica quick-action create --name "Code Review" --agent Reviewer --prompt-file ./review.md
multica quick-action create --name "Handoff" --squad "Backend Squad" --visibility public --prompt "Take over from here."

# Update, archive, restore (alias: unarchive), or permanently delete
multica quick-action update "Code Review" --squad "Review Squad"
multica quick-action update "Code Review" --clear-target
multica quick-action archive "Code Review"
multica quick-action restore "Code Review"
multica quick-action delete "Code Review"

# Run a quick action on an issue (or preview without posting)
multica quick-action run "Code Review" MUL-123 --dry-run
multica quick-action run "Code Review" MUL-123
```

Создание, обновление, архивирование, восстановление и удаление быстрых действий требуют участника-человека. Для `--visibility public` нужны роль `owner` или `admin` пространства и публично вызываемый исполнитель. При запуске агента приватные действия доступны только тогда, когда запуск инициирован их создателем в среде выполнения, которая всё ещё принадлежит этому участнику. Запуски других участников видят только публичные действия.

<a id="agent-skills"></a>

## Навыки агентов

```bash
multica agent list
multica agent skills list <agent-id>
multica agent skills add <agent-id> --skill-ids <skill-id>
multica agent skills remove <agent-id> --skill-ids <skill-id>
```

`add` и `remove` меняют только перечисленные навыки. `set` заменяет весь список. При ID через запятую `remove` отключает навыки по одному и останавливается при первой ошибке без отмены предыдущих удалений. Перед повтором проверьте `list`.

<a id="docs"></a>

## Документы

Управляйте документами рабочего пространства и личными документами (`Only me`), папками, историей версий и обсуждениями документов:

```bash
# List docs and folders, search titles and content, or read a doc
multica doc list [--scope workspace|private|all]
multica doc search "onboarding" --limit 20 [--scope workspace|private|all]
multica doc get <doc-id>
multica doc get <doc-id> --output content     # Markdown body only

# Create, replace quoted text (safe while people are editing), or update a full doc
multica doc create --title "Runbook" --folder <folder-id> --visibility workspace|private \
  --content-file ./runbook.md --message "Initial draft"
multica doc edit <doc-id> --old "Owner: TBD" --new "Owner: Dana"
multica doc update <doc-id> --base-revision <revision> --content-file ./runbook.md

# Move a doc into a folder, back to the top level, or switch visibility (publish / reclaim)
multica doc move <doc-id> --folder <folder-id> [--visibility workspace|private]
multica doc move <doc-id> --folder root [--visibility workspace|private]

# Read version history or restore an earlier version (creates a new version)
multica doc history <doc-id>
multica doc history <doc-id> --version 3 --output content
multica doc restore <doc-id> --version 3 --base-revision <revision>

# Read discussions and reply in an existing thread
multica doc comment list <doc-id> [--thread <comment-id>] [--include-resolved]
multica doc comment add <doc-id> --parent <comment-id> --content-file ./reply.md

# Manage folders
multica doc folder list [--scope workspace|private|all]
multica doc folder create --title "Runbooks" [--parent <folder-id>|root] [--visibility workspace|private]
multica doc folder update <folder-id> --title "Engineering Runbooks"
multica doc folder move <folder-id> --parent <folder-id>|root [--visibility workspace|private]
```

`doc list`, `doc search` и `doc folder list` принимают `--scope workspace|private|all`. Запуски агентов по умолчанию используют `workspace`, если явно не запрошены `private` или `all`. `doc create`, `doc move`, `doc folder create` и `doc folder move` принимают `--visibility workspace|private`; менять видимость через `doc move` / `doc folder move` может только человек. `doc edit` принимает `--old` / `--old-file`, `--new` / `--new-file` и `--replace-all` без обязательного `--base-revision`, что позволяет безопасно редактировать одновременно с людьми. `doc update` и `doc restore` требуют `--base-revision` из `doc get`. Начать, завершить или удалить обсуждение, удалить документ или папку можно в приложении, а не CLI.

Документ пространства вмещает **262 144 символа** (кодовые точки Unicode). `doc create`, `doc update`, `doc edit` и `doc restore` отклоняют превышение HTTP 413 (`field_too_long`). Если сохранённый документ уже превышает предел, длину можно сохранить или сократить, но нельзя увеличить. При длине более **65 536 символов** правки сохраняются через API с проверкой ревизии, а не совместное редактирование в реальном времени.

<a id="multica-mcp-stdio-bridge"></a>

## Multica MCP: мост stdio

Предоставьте рабочее пространство Multica внешним агентам программирования и MCP-клиентам как локальный сервер Model Context Protocol (MCP) по stdio, без OAuth и отдельного статического токена:

```bash
# Pin calls to a specific workspace slug (forwards to /w/<slug>/mcp)
multica mcp --workspace <workspace-slug>

# Or pass an explicit personal access token (defaults to MULTICA_TOKEN or logged-in profile)
multica mcp --workspace <workspace-slug> --token mul_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
```

`multica mcp` читает из stdin сообщения JSON-RPC 2.0, разделённые переводом строки, и пересылает по HTTP. Slug закрепляет подключение за одним пространством через `<server-url>/w/<slug>/mcp`. При UUID мост отправляет запросы на `<server-url>/mcp` и задаёт пространство по умолчанию в `X-Workspace-ID`. Аргумент инструмента `workspace` может переопределить его в пределах области токена. Токен одного пространства остаётся привязан к нему.

Мост передаёт `initialize.clientInfo.name` в `X-MCP-Client`, чтобы комментарии и журнал аудита указывали внешний клиент. Настройка удалённого Streamable HTTP с OAuth 2.1 и резервным статическим токеном доступна в настройках Multica MCP.

<a id="other-commands"></a>

## Остальные команды

```bash
multica version              # Show CLI version and commit hash
multica update               # Update to latest version
```

<a id="output-formats"></a>

## Форматы вывода

Большинство команд поддерживает два формата `--output`:

- `table` — читаемая таблица, стандартная для списков;
- `json` — структурированный JSON для скриптов и автоматизации.

```bash
multica issue list --output json
multica daemon status --output json
```

<a id="error-messages"></a>

## Сообщения об ошибках

CLI пропускает ошибки команд, возвращаемые обработчику верхнего уровня, через единый слой пользовательских сообщений (`server/internal/cli/errors.go`). Терминал показывает краткую фразу с действием вместо исходной ошибки Go, строки статуса HTTP или внутренней цепочки `resolve issue: ...`. Некоторые команды печатают собственный вывод или выполняют намеренно короткие проверки, например проверку доступности `/health` в `setup`, и не проходят через этот слой. Исходные подробности доступны по запросу через `--debug`.

<a id="what-you-see"></a>

### Что выводится

- **Понятное сообщение в одну строку.** Сетевые ошибки — тайм-аут, DNS, отказ подключения, TLS — и ошибки HTTP 401/403/404/409/400·422/429/5xx показываются одной фразой с дальнейшим действием. Например, тайм-аут предлагает проверить сеть или увеличить `MULTICA_HTTP_TIMEOUT`, а 401 — выполнить `multica login`.
- **Сообщения проверки от сервера сохраняются.** При 400/422 с сообщением сервера оно выводится дословно (`Invalid request: <server message>`). Только при его отсутствии появляется общий совет проверить значения или вызвать --help.
- **Внутренние данные по умолчанию скрыты.** Исходные URL, строки статуса, тела JSON и цепочки внутренних операций показываются только по запросу.

<a id="language"></a>

### Язык

По умолчанию сообщения **английские**, как остальная справка CLI. Если в `LC_ALL`, `LC_MESSAGES` или `LANG`, в таком порядке приоритета, обнаружена китайская локаль, сообщения становятся **китайскими**. Флаг не нужен; задайте локаль обычным способом:

```bash
LANG=zh_CN.UTF-8 multica issue get MUL-9999   # 错误信息显示为中文
```

<a id="exit-codes"></a>

### Коды завершения

Код завершения зависит от класса ошибки, позволяя скриптам выбирать обработку:

| Код завершения | Значение |
| --- | --- |
| `0` | Успех |
| `1` | Общая или неклассифицированная ошибка |
| `2` | Сетевая ошибка: тайм-аут, DNS, отказ подключения, TLS, отсутствие сети |
| `3` | Аутентификация или авторизация: HTTP 401, 403 |
| `4` | Не найдено: HTTP 404 |
| `5` | Проверка входных данных: HTTP 400, 422 |

```bash
multica issue get MUL-9999
if [ $? -eq 4 ]; then echo "no such issue"; fi
```

<a id="seeing-the-full-detail---debug"></a>

### Полные подробности (`--debug`)

Глобальный флаг `--debug` либо `MULTICA_DEBUG=1` выводит полную исходную цепочку ошибки под понятным сообщением: внутренние операции, метод, путь и статус запроса, исходное тело ответа. Используйте при сообщении об ошибке или для точного понимания ответа сервера:

```bash
multica issue list --debug
MULTICA_DEBUG=1 multica issue update MUL-1234 --title "x"
```

<a id="request-timeout"></a>

### Тайм-аут запроса

Стандартный тайм-аут API-запросов — 30 секунд. Для медленной сети задайте `MULTICA_HTTP_TIMEOUT`: длительность Go (`45s`, `2m`) либо число секунд (`45`). Предельное время команд всегда не меньше этого значения, поэтому увеличение действует для всех команд.

```bash
MULTICA_HTTP_TIMEOUT=60s multica issue list
```

<a id="stall-detection-skill-commands"></a>

### Обнаружение остановки передачи: команды навыков

Общий тайм-аут прерывает даже работающую передачу: большой навык, непрерывно поступающий по медленной сети, обрывается посередине, а неработающее соединение остаётся открытым до истечения всего срока. Поэтому команды `skill` завершаются при отсутствии *прогресса*:

- Чтение без получения байтов в течение **15 секунд** немедленно завершается ошибкой остановившейся передачи, а не тайм-аута.
- Передача, продолжающая получать байты, завершается полностью независимо от длительности в пределах общего предела запроса **10 минут**.

Изменить срок ожидания прогресса можно через `MULTICA_HTTP_STALL_TIMEOUT` в том же формате, что `MULTICA_HTTP_TIMEOUT`. Если задан только `MULTICA_HTTP_TIMEOUT`, он применяется и здесь как срок ожидания прогресса: максимальное ожидание ответа сервера, а не максимальная длительность загрузки.

```bash
MULTICA_HTTP_STALL_TIMEOUT=45s multica skill get <id>
```

Остальные команды используют общий тайм-аут выше. Обнаружение остановки сначала применяется к навыкам, поскольку их содержимое даёт самые большие ответы CLI. Сам механизм не ограничен навыками.

<a id="skill-payload-size"></a>

### Размер содержимого навыка

`multica skill get` и `multica skill files list` по умолчанию возвращают **только метаданные**: путь, размер в байтах и хеш содержимого каждого файла, а также размер и хеш тела SKILL.md. Размеры помогают найти большой файл и доступны независимо от объёма навыка.

Для получения содержимого передайте `--with-content`:

```bash
multica skill files list <id>                  # paths and sizes
multica skill files list <id> --with-content   # bodies inlined
```

Оба API-эндпоинта принимают `?include=content` и `?include=metadata`. Без них оба по-прежнему возвращают `content`, поэтому обновление сервера не меняет ответ для необновлённого клиента. Сокращённый ответ запрашивает сам CLI.

<a id="safe-concurrent-skill-edits"></a>

### Безопасное параллельное редактирование навыков

`multica skill get` включает поле `revision`, в таблице — колонку `REVISION`. Значение увеличивается на 1 при каждой записи навыка или его дополнительных файлов. Передавайте `--base-revision <revision>` в `skill update`, `skill files upsert` и `skill files delete`, чтобы не перезаписывать параллельные изменения:

```bash
multica skill get <skill-id> --with-content --output json
multica skill update <skill-id> --content-file ./SKILL.md --base-revision <revision>
multica skill files upsert <skill-id> --path notes.md --content-file ./notes.md --base-revision <revision>
multica skill files delete <skill-id> <file-id> --base-revision <revision>
```

Если навык изменился после `--base-revision`, сервер возвращает HTTP 409 с `"code": "revision_conflict"` и текущей `actual_revision`, оставляя навык без изменений. Прочитайте его через `multica skill get --with-content`, объедините изменения и повторите с новой ревизией. Без `--base-revision` для старых скриптов сохраняется правило последней записи.

<a id="custom-runtime-compatibility-targets"></a>

### Совместимость пользовательских профилей среды выполнения

Создавайте профили через `multica runtime profile create`, выбирая совместимый инструмент флагом `--runtime-type`. Прежний `--protocol-family` продолжает работать, а сервер выводит `protocol_family`, например `pi` для `omp`:

```bash
multica runtime profile create --runtime-type omp --command-name omp \
  --display-name "Custom Oh-My-Pi" --fixed-args '["--flag","value"]'
multica runtime profile update <profile-id> --fixed-args '[]'
multica runtime profile list
```

Неизменяемый `runtime_type` определяет обнаружение моделей, пути навыков и поведение запуска; среда выполнения сохраняет происхождение из пользовательского профиля. `--command-name` принимает только исполняемый файл; `--fixed-args` — JSON-массив строк по правилам `agent --custom-args`, отклоняя `null`, не-массивы и нестроковые элементы до запроса. При `update` отсутствие `--fixed-args`, в том числе при смене `--command-name`, сохраняет фиксированные аргументы; `--fixed-args '[]'` очищает их. `runtime profile list` показывает колонку `FIXED_ARGS`. `create` по умолчанию привязывает профиль к этому компьютеру: `MULTICA_DAEMON_ID`, если задан, иначе ID его демона. `--daemon-id <id>` выбирает другой зарегистрированный локальный компьютер, а `update --daemon-id <id>` привязывает прежний профиль без области действия. Существующие профили и прежний флаг `--protocol-family` сохраняют исходный целевой инструмент.
