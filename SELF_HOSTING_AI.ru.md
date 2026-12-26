<a id="self-hosting-setup-for-ai-agents"></a>

# Самостоятельное размещение: настройка для ИИ-агентов

Этот документ предназначен для выполнения ИИ-агентами. Точно следуйте шагам,
чтобы развернуть локальную установку Multica и подключиться к ней.

<a id="prerequisites"></a>

## Требования

- Git, curl, OpenSSL, Docker и Docker Compose версии 2 или новее в macOS или Linux.
- Хотя бы один [поддерживаемый ИИ-инструмент разработки](https://multica.ai/docs/ru/install-agent-runtime), например `claude` или `codex`, доступный в `PATH`, с выполненным входом.

Запускайте настройку в локальном терминале вне запусков агентов, управляемых Multica.
Установщик может загрузить CLI из GitHub Releases без Homebrew. В ручной настройке
ниже используются Make и Homebrew.

<a id="install"></a>

## Установка

```bash
# Install CLI + provision self-host server
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash -s -- --with-server

# Configure CLI for localhost, authenticate, and start daemon
multica setup self-host
```

Дождитесь сообщения сервера `✓ Multica server is running and CLI is ready!`,
прежде чем выполнять `multica setup self-host`.

**Ожидаемый результат:**

- Веб-интерфейс по адресу http://localhost:3000.
- Сервер по адресу http://localhost:8080.
- CLI `multica` установлен и настроен для localhost.

<a id="alternative-manual-setup"></a>

## Альтернатива: ручная настройка

```bash
git clone https://github.com/multica-ai/multica.git
cd multica
make selfhost
brew install multica-ai/tap/multica
multica setup self-host
```

Команда `multica setup self-host`:

1. Проверяет сервер и сохраняет [определённые адреса](https://github.com/multica-ai/multica/blob/main/CLI_AND_DAEMON.ru.md#setup). Если адреса не переопределены и не сохранены, используются `http://localhost:8080` и `http://localhost:3000`.
2. Открывает браузер для входа. Если настроены SMTP или Resend, используйте код из письма. Иначе возьмите сгенерированный код из журналов сервера.
3. Автоматически обнаруживает рабочие пространства.
4. Запускает демон в фоновом режиме.

<a id="verification"></a>

## Проверка

```bash
multica daemon status
```

В выводе должны быть статус `running` и обнаруженные агенты.

<a id="stopping"></a>

## Остановка

```bash
# Stop the daemon
multica daemon stop

# Stop the Compose stack created by the installer
cd "${MULTICA_INSTALL_DIR:-$HOME/.multica/server}" &&
  docker compose -f docker-compose.selfhost.yml down
```

При ручной настройке вместо этого выполните `make selfhost-stop` из клонированного репозитория.

<a id="custom-ports"></a>

## Другие порты

Если стандартные порты (8080/3000) заняты:

1. Отредактируйте `.env` и измените `PORT` и `FRONTEND_PORT`. Это порты хоста; внутри контейнеров остаются 8080/3000, поэтому пересборка не требуется.
2. Выполните `make selfhost`.
3. Выполните `multica setup self-host --port <PORT> --frontend-port <FRONTEND_PORT>`.

Изменяйте файл, а не полагайтесь на переменные окружения: `make` подключает `.env`
через `include`, поэтому значение из файла имеет приоритет над одноимённой переменной
оболочки (`PORT=9100 make selfhost` игнорируется, если в `.env` задан `PORT`).
Присваивание в аргументах команды действует (`make selfhost PORT=9100`). При прямом
вызове Docker Compose порядок снова обратный: окружение имеет приоритет над `.env`.

`BACKEND_PORT` — необязательный псевдоним, который переопределяет `PORT` для сервера;
далее по приоритету идут `API_PORT` и `SERVER_PORT`. При любом способе настройки
адрес в сообщении о запуске считывается из Docker Compose и соответствует порту,
на котором стек действительно опубликован.

<a id="troubleshooting"></a>

## Устранение неполадок

- **Сервер не готов:** `docker compose -f docker-compose.selfhost.yml logs backend`.
- **Веб-интерфейс не готов:** `docker compose -f docker-compose.selfhost.yml logs frontend`.
- **Проблемы с демоном:** `multica daemon logs`.
- **Проверки состояния:** `curl http://localhost:8080/health` проверяет работоспособность процесса, `curl http://localhost:8080/readyz` — готовность с учётом зависимостей.
