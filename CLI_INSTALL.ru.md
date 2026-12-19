<a id="multica-cli--installation-guide-for-ai-agents"></a>

# Multica CLI — руководство по установке для ИИ-агентов

> **Аудитория:** этот документ предназначен для последовательного чтения и выполнения ИИ-агентами (Claude Code, Codex и другими). Каждый шаг содержит точные команды оболочки, ожидаемые результаты и действия при ошибках.

<a id="one-line-instruction-for-users"></a>

## Краткая инструкция для пользователей

Передайте своему ИИ-агенту эту инструкцию:

```
Fetch https://github.com/multica-ai/multica/blob/main/CLI_INSTALL.md and follow the instructions to install Multica CLI, log in, and start the daemon on this machine.
```

---

<a id="step-1-check-if-multica-cli-is-already-installed"></a>

## Шаг 1. Проверьте, установлен ли Multica CLI

Выполните:

```bash
multica version
```

- **Если выводится строка версии** (например, `multica v0.x.x`), переходите к **шагу 3**.
- **Если команда не найдена**, переходите к **шагу 2**.

---

<a id="step-2-install-the-multica-cli"></a>

## Шаг 2. Установите Multica CLI

> **Пользователи Windows:** переходите к [варианту C: Windows (PowerShell)](#option-c-windows-powershell).

<a id="option-a-homebrew-preferred--macoslinux"></a>

### Вариант A: Homebrew (рекомендуется для macOS/Linux)

Проверьте доступность Homebrew:

```bash
which brew
```

Если `brew` найден, установите CLI через Homebrew:

```bash
brew install multica-ai/tap/multica
```

Затем проверьте:

```bash
multica version
```

Если версия успешно выводится, переходите к **шагу 3**.

Для последующего обновления выполните:

```bash
brew upgrade multica-ai/tap/multica
```

<a id="option-b-download-from-github-releases-macoslinux-no-homebrew"></a>

### Вариант B: загрузка из GitHub Releases (macOS/Linux без Homebrew)

Без Homebrew установщик определяет ОС и архитектуру процессора, затем загружает
соответствующий архив CLI из GitHub Releases.

```bash
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash
```

Проверьте установку в своей оболочке:

```bash
multica version
```

Если команда не найдена, проверьте, добавлен ли в `PATH` каталог установки,
указанный скриптом. Если CLI установлен в `~/.local/bin`, может потребоваться
перезапуск оболочки.

<a id="option-c-windows-powershell"></a>

### Вариант C: Windows (PowerShell)

Выполните в PowerShell (права администратора не нужны):

```powershell
irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex
```

Команда загружает последнюю версию исполняемого файла для Windows из GitHub Releases,
устанавливает его в `%USERPROFILE%\.multica\bin\` и добавляет этот каталог
в пользовательский PATH.

Проверьте:

```powershell
multica version
```

**Если проверка не удалась:**

- Перезапустите терминал, чтобы применился обновлённый PATH.
- Если политика выполнения блокирует скрипт, выполните `Set-ExecutionPolicy -Scope CurrentUser -ExecutionPolicy RemoteSigned`, затем повторите запуск.

---

<a id="step-3-connect-to-multica"></a>

## Шаг 3. Подключитесь к Multica

Выполняйте команды в терминале на машине пользователя. Запуск агента под
управлением Multica не может изменить CLI-профиль пользователя или запустить демон.
Убедитесь, что установлен хотя бы один [поддерживаемый инструмент разработки](https://multica.ai/docs/ru/install-agent-runtime)
и в нём выполнен вход.

Настройте новый профиль Multica Cloud:

```bash
multica setup
```

Для самостоятельно размещённой установки используйте `multica setup self-host`.
Для удалённого сервиса укажите оба адреса: API и веб-приложения.

```bash
multica setup self-host --server-url https://api.example.com --app-url https://app.example.com
```

`setup` сохраняет адреса, открывает браузер для подтверждения входа пользователем,
обнаруживает рабочие пространства и запускает демон. При работе через SSH добавьте
к команде настройки `--remote`. Попросите пользователя открыть выведенный URL
на устройстве с доступом к веб-приложению и вставить одноразовый код в исходный терминал.

Если профиль уже указывает на нужные сервер и веб-приложение, команды `multica login`
или `multica login --remote` позволяют войти повторно без настройки. Чтобы использовать
[личный токен доступа](https://multica.ai/docs/ru/auth-tokens#personal-access-tokens),
попросите пользователя выполнить `multica login --token` и ввести токен в приглашении.

Проверьте:

```bash
multica auth status
```

В выводе должны отображаться вошедший пользователь и URL сервера.

---

<a id="step-4-check-the-daemon-and-start-it-if-needed"></a>

## Шаг 4. Проверьте демон и при необходимости запустите его

Сначала проверьте, работает ли демон:

```bash
multica daemon status
```

- **Если статус — "running"**, переходите к **шагу 5**.
- **Если статус — "stopped"**, запустите демон:

```bash
multica daemon start
```

Подождите 3 секунды и проверьте:

```bash
multica daemon status
```

В выводе должны отображаться статус `running` и обнаруженные агенты
(например, `claude`, `codex`, `copilot`, `opencode`, `openclaw`, `hermes`, `pi`,
`cursor-agent`, `grok`).

**Если демон не запускается:**

- Проверьте журналы: `multica daemon logs`.
- При конфликте портов демон, возможно, уже запущен с другим профилем.
- Если агенты не обнаружены, убедитесь, что установлен хотя бы один ИИ CLI (`claude`, `codex`, `copilot`, `opencode`, `openclaw`, `hermes`, `pi`, `cursor-agent` или `grok`) и он доступен через `$PATH`.

---

<a id="step-5-verify-everything-is-working"></a>

## Шаг 5. Проверьте работу системы

Выполните:

```bash
multica daemon status
```

Убедитесь, что:

1. Статус — `running`.
2. Указан хотя бы один агент (например, `claude`, `codex`, `copilot`, `opencode`, `openclaw`, `hermes`, `pi`, `cursor-agent` или `grok`).
3. Демон отслеживает хотя бы одно рабочее пространство.

Если список агентов пуст, сообщите пользователю:

> «Демон Multica работает, но CLI ИИ-агентов не обнаружены. Установите хотя бы один поддерживаемый CLI (`claude`, `codex`, `copilot`, `opencode`, `openclaw`, `hermes`, `pi`, `cursor-agent` или `grok`), затем перезапустите демон командой `multica daemon stop && multica daemon start`».

---

<a id="summary"></a>

## Итог

После выполнения всех шагов сообщите пользователю:

> «Multica CLI установлен, демон работает. Теперь агенты из ваших рабочих пространств могут выполнять задачи на этой машине. Управлять рабочими пространствами можно командой `multica workspace list`, а просматривать журналы демона — командой `multica daemon logs -f`».
