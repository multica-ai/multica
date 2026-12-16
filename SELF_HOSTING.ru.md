<a id="self-hosting-guide"></a>

# Руководство по самостоятельному размещению

Разверните Multica в своей инфраструктуре за несколько минут.

<a id="architecture"></a>

## Архитектура

| Компонент | Описание | Технология |
|-----------|-------------|------------|
| **Сервер** | REST API и сервер WebSocket | Go, один исполняемый файл |
| **Веб-интерфейс** | Веб-приложение | Next.js 16 |
| **База данных** | Основное хранилище | PostgreSQL 17 (`pgcrypto` + `pg_trgm`) |
| **Collab**, необязательно | Совместное редактирование документов в реальном времени | Node.js (Hocuspocus + Yjs) |

Каждый пользователь, запускающий ИИ-агентов локально, также устанавливает
**CLI `multica`** и запускает **демон агентов** на своей машине.

<a id="anonymous-deployment-telemetry"></a>

## Анонимная телеметрия установки

API-сервер собственной установки отправляет один анонимный снимок состояния
установки за сутки UTC на фиксированный адрес Multica
`https://telemetry.multica.ai/v1/telemetry/events`. Это помогает мейнтейнерам
понимать, какие версии используются, диапазоны размеров установок,
общий объём запусков и число активных участников. Адрес встроен
в сервер и не перенаправляется настройками.

Снимок содержит только версию выпуска; сгруппированные по диапазонам количества
рабочих пространств, уникальных людей-участников, активных агентов и демонов,
наблюдавшихся за предыдущие 24 часа; суммарное число начатых, завершённых,
ошибочных и отменённых запусков за этот период; а также количества участников
по диапазонам, которые открывали веб-приложение или Desktop после входа
и лично запускали агентов за предыдущие 1, 7 и 28 полных суток UTC.
Личными считаются назначение, упоминание, комментарий, чат, ручной запуск
и повтор, но не автопилоты и делегирование между агентами. Участники
подсчитываются в пределах установки и никогда не идентифицируются.
Снимок не включает имена, email и домены, IP-адреса, бизнес-идентификаторы,
сведения о хостах и устройствах, репозиториях и организациях, моделях
и плагинах, запросы и ответы, комментарии и чаты, пути, токены и расходы,
учётные данные, ошибки, стеки или журналы. Телеметрия не используется
для оплаты, лицензирования, аутентификации или решений безопасности.

Телеметрия включена по умолчанию. Чтобы остановить сбор и сетевую отправку,
задайте `DO_NOT_TRACK=1` или `DO_NOT_TRACK=true` для API-сервера и пересоздайте
или перезапустите сервер. Идентичность установки остаётся в PostgreSQL,
поэтому повторное включение не создаёт новую. `ANALYTICS_DISABLED`
управляет отдельной интеграцией PostHog и не выключает эту телеметрию Multica.

При копировании производственной базы для staging или тестов очистите
в копии таблицу `instance_telemetry_state` до запуска API-сервера
либо задайте `DO_NOT_TRACK=true`. Иначе установки разделят одну идентичность,
и снимки за один день могут незаметно исключать друг друга как дубликаты.

<a id="quick-install-recommended"></a>

## Быстрая установка (рекомендуется)

Две команды настраивают сервер, CLI и конфигурацию.

<details open>
<summary><b>macOS / Linux</b></summary>

<br/>

```bash
# 1. Install CLI + provision the self-host server
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash -s -- --with-server

# 2. Configure CLI, authenticate, and start the daemon
multica setup self-host
```
</details>
<details>
<summary><b>Windows (PowerShell)</b></summary>

<br/>

```powershell
# 1. Install CLI + provision the self-host server
$env:MULTICA_MODE="with-server"; irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex

# 2. Configure CLI, authenticate, and start the daemon
multica setup self-host
```
</details>

Установщик получает файлы самостоятельного размещения, загружает официальные
образы Multica из GHCR и устанавливает CLI `multica`. В новом профиле
без переопределения URL команда `multica setup self-host` подключается
к localhost. Если уже используется другой сервер, проверьте показанные адреса
до подтверждения или выберите отдельный [профиль CLI](CLI_AND_DAEMON.ru.md#profiles).

Откройте http://localhost:3000. Если настроены SMTP или Resend, найдите
код подтверждения в почте. Иначе возьмите сгенерированный код из журналов
сервера. Подробнее в [шаге 2 — вход](#step-2--log-in).

> **Требования:** Git, Docker и Docker Compose версии 2 или новее.
> Установщик macOS/Linux также использует OpenSSL для генерации секретов
> нового файла `.env`.
>
> **Нужен только CLI?** Если сервер уже работает, а на машине macOS/Linux
> нужен только CLI, установите через Homebrew:
>
> ```bash
> brew install multica-ai/tap/multica
> ```

---

<a id="step-by-step-setup-alternative"></a>

## Пошаговая настройка (альтернатива)

Если предпочитаете выполнять каждый шаг вручную:

<a id="step-1--start-the-server"></a>

### Шаг 1 — запуск сервера

**Требования:** Docker и Docker Compose.

```bash
git clone https://github.com/multica-ai/multica.git
cd multica
make selfhost
```

`make selfhost` автоматически создаёт `.env` из примера, генерирует
случайный `JWT_SECRET` и запускает службы через Docker Compose.

По умолчанию загружаются образы последнего стабильного выпуска из GHCR.
Чтобы собрать сервер и веб-приложение из текущей рабочей копии,
выполните `make selfhost-build`. Если выбранный тег GHCR ещё не опубликован,
`make selfhost` предлагает `make selfhost-build` как запасной вариант. `make selfhost-build` использует
теги `multica-backend:dev` / `multica-web:dev`, не перезаписывая загруженные
образы `:latest`.

После запуска:

- **Веб-интерфейс:** http://localhost:3000.
- **API-сервер:** http://localhost:8080.

> **Примечание:** для ручного выполнения команд Compose см.
> [Ручная настройка Docker Compose](#manual-docker-compose-setup).

> **Совместное редактирование документов, необязательно:** документы
> сохраняются через API и без дополнительной службы. Для одновременного
> редактирования добавьте `COLLAB_SECRET=<output of openssl rand -hex 32>`
> и `COMPOSE_PROFILES=collab` в `.env` и снова выполните `make selfhost`.
> Это запускает службу `collab`. Задайте обе переменные вместе.
> См. [Расширенная настройка → Совместное редактирование документов](SELF_HOSTING_ADVANCED.ru.md#live-doc-co-editing-optional).

<a id="step-2--log-in"></a>

### Шаг 2 — вход

Откройте http://localhost:3000 в браузере. Стек самостоятельного размещения
Docker по умолчанию использует `APP_ENV=production` из
`docker-compose.selfhost.yml`. Фиксированного кода подтверждения по умолчанию нет.
Выберите один из способов:

- **Email, рекомендуется для производственной установки:** настройте SMTP или `RESEND_API_KEY` в `.env` и выполните `docker compose -f docker-compose.selfhost.yml up -d backend`. См. [Расширенная настройка → Почта](SELF_HOSTING_ADVANCED.ru.md#email-required-for-authentication).
- **Без настроенной почты:** код генерируется сервером и выводится в журнал контейнера; ищите `[DEV] Verification code for ...:`. Подходит для разовой проверки на одной машине.
- **Детерминированные локальные или закрытые тесты:** задайте `APP_ENV=development` (либо `dev`, `local`, `test`) и `MULTICA_DEV_VERIFICATION_CODE=888888` в `.env`, затем перезапустите сервер. Для любого другого значения `APP_ENV`, включая пустое и `production`, фиксированный код игнорируется.

Изменения `ALLOW_SIGNUP`, `DISABLE_WORKSPACE_CREATION`,
`WORKSPACE_CREATION_ALLOWED_EMAILS`, `ACCESS_ALLOWED_EMAILS` и `GOOGLE_CLIENT_ID`
также действуют после перезапуска сервера или стека Compose.
Веб-интерфейс читает `ALLOW_SIGNUP`, `DISABLE_WORKSPACE_CREATION`
и `GOOGLE_CLIENT_ID` из `/api/config` во время работы, поэтому пересборка
не нужна. `WORKSPACE_CREATION_ALLOWED_EMAILS` и `ACCESS_ALLOWED_EMAILS`
используются только сервером и не раскрываются через `/api/config`.
Порядок ограничения создания пространств, выдачи этого права отдельным
пользователям и ограничения всей установки описан
в [Расширенная настройка → Регистрация](SELF_HOSTING_ADVANCED.ru.md#signup-controls-optional).

> **Предупреждение:** **не** задавайте `MULTICA_DEV_VERIFICATION_CODE`
> на публично доступной установке: знающий email сможет войти с этим кодом.

<a id="step-3--install-cli--start-daemon"></a>

### Шаг 3 — установка CLI и запуск демона

Демон работает на локальной машине, не внутри Docker. Он обнаруживает
установленные CLI ИИ-агентов, регистрирует их на сервере и выполняет задачи,
когда агентам назначают работу.

Каждый участник, желающий запускать агентов локально, выполняет следующее.

<a id="a-install-the-cli-and-an-ai-agent"></a>

### a) Установка CLI и ИИ-агента

```bash
brew install multica-ai/tap/multica
```

Также нужен хотя бы один CLI ИИ-агента:

- [Claude Code](https://docs.anthropic.com/en/docs/claude-code) — `claude` в PATH.
- [Antigravity CLI](https://antigravity.google/docs/cli-install) — `agy` в PATH.
- [CodeBuddy Code](https://www.codebuddy.ai/docs/cli/quickstart) — `codebuddy` в PATH.
- [DevEco Code](https://gitcode.com/openharmony-sig/deveco-code) — `deveco` в PATH.
- [Codex](https://github.com/openai/codex) — `codex` в PATH.
- [GitHub Copilot CLI](https://docs.github.com/en/copilot) — `copilot` в PATH.
- [OpenClaw](https://github.com/openclaw/openclaw) — `openclaw` в PATH.
- [OpenCode](https://github.com/anomalyco/opencode) — `opencode` в PATH.
- [Huawei Cloud CodeArts](https://support.huaweicloud.com/qs-codeartssnap/codeartsagent_qs_0004.html) — `codearts` в PATH.
- [Hermes](https://github.com/NousResearch/hermes) — `hermes` в PATH.
- [Pi](https://pi.dev/) — `pi` в PATH.
- [Cursor Agent](https://cursor.com/) — `cursor-agent` в PATH.
- Kimi — `kimi` в PATH.
- [Reasonix](https://github.com/esengine/DeepSeek-Reasonix) — `reasonix` в PATH; сначала выполните `reasonix setup`.
- Dim — `dim` в PATH.
- Kiro CLI — `kiro-cli` в PATH.
- Qoder CLI — `qodercli` в PATH.
- Qoder CN CLI — `qoderclicn` в PATH.
- Trae CLI — `traecli` в PATH.
- [Grok Build CLI](https://docs.x.ai/) — `grok` в PATH.
- Qwen Code — `qwen` в PATH.
- [Amp](https://ampcode.com/docs/cli) — `amp` в PATH на macOS, Linux или Windows через WSL; задайте токен Amp в `AMP_API_KEY` на машине демона.
- [Factory Droid](https://docs.factory.com/droid-exec/overview) — нативный `droid` версии 1.8.0+ в PATH; войдите или задайте `FACTORY_API_KEY` на машине демона. В Linux нужен glibc.
- [QwenPaw](https://github.com/agentscope-ai/QwenPaw) — `qwenpaw` в PATH; модель выбирается в собственных настройках QwenPaw.
- [MiniMax Code CLI](https://www.npmjs.com/package/@minimax-ai/code) — `mcode` версии 0.1.2+ в PATH. Установите поддерживаемый Node.js (`>=22.19 <23` или `>=24 <27`), выполните `npm install --global @minimax-ai/code@latest`, затем `mcode login`.
- [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) — `dsh` в PATH с установленным профилем среды Multica; задайте `DEEPSEEK_API_KEY`.
- [Devin CLI](https://docs.devin.ai/cli/quickstart) — `devin` версии 3000.3.22+ в PATH; сначала `devin auth login`.
- [Muse Code](https://dev.meta.ai/docs/muse-code) — `muse` версии 1.4.10+ в PATH.
- [Oh-My-Pi](https://omp.sh) — `omp` в PATH.
- [ZeroClaw](https://github.com/zeroclaw-labs/zeroclaw/blob/master/docs/book/src/getting-started/quickstart.md#install) — `zeroclaw` версии 0.8.0+ в PATH.
- [ZCode](https://zcode.z.ai/) — `zcode` версии 0.16.0+ в PATH или ZCode Desktop на macOS/Linux.

<a id="b-one-command-setup"></a>

### b) Настройка одной командой

```bash
multica setup self-host
```

Команда автоматически:

1. Использует [настроенные адреса](CLI_AND_DAEMON.ru.md#setup), по умолчанию `localhost` с портами 8080/3000 при новой локальной настройке.
2. Проверяет, что `<server-url>/health` возвращает HTTP 200 и JSON с `"status":"ok"`, до сохранения адресов и открытия браузера для входа.
3. Обнаруживает ваши рабочие пространства.
4. Запускает демон в фоне.

Для собственных доменов:

```bash
multica setup self-host --server-url https://api.example.com --app-url https://app.example.com
```

Для SSH добавьте `--remote`. Откройте выведенный URL на устройстве,
доступном веб-приложению, подтвердите вход и вставьте одноразовый код
в исходный терминал.

Для проверки демона:

```bash
multica daemon status
```

> **Альтернатива:** см. [Ручная настройка CLI](#manual-cli-configuration).

<a id="step-4--verify--start-using"></a>

### Шаг 4 — проверка и начало работы

1. Откройте пространство в веб-приложении по адресу http://localhost:3000.
2. Перейдите в **Команда → Среды выполнения** на боковой панели: там должна быть ваша машина.
3. Откройте **Команда → Агенты** и создайте агента.
4. Создайте задачу и назначьте агенту: он заберёт работу автоматически.

---

<a id="kubernetes-deployment-alternative"></a>

## Развёртывание в Kubernetes (альтернатива)

При наличии кластера Kubernetes вместо Docker Compose можно использовать
опубликованный OCI Helm chart `oci://ghcr.io/multica-ai/charts/multica`
или исходный chart в [`deploy/helm/multica/`](deploy/helm/multica/).
Он рассчитан на типичный k3s / k8s с Ingress-контроллером и стандартным
StorageClass `ReadWriteOnce`. Разрабатывался для k3s + Traefik + `local-path`
и должен работать в других кластерах с небольшими изменениями.

Chart создаёт в целевом пространстве имён:

- `multica-postgres` — `pgvector/pgvector:pg17` с PVC на 10Gi.
- `multica-backend` — API/WS-сервер Go. По умолчанию для загрузок используется PVC `ReadWriteOnce` на 5Gi. Если настроен S3 через `backend.config.s3Bucket` и PVC вообще не нужен, задайте `backend.uploads.persistence.enabled=false`.
- `multica-frontend` — автономный сервер Next.js.
- `multica-collab` — совместное редактирование, только при `collab.enabled=true`; см. [Совместное редактирование](#live-doc-co-editing-optional).
- Два ресурса `Ingress`: для веб-хоста и сервера.
- ConfigMap `multica-config`, формируемый из `values.yaml`.

Secret `multica-secrets` **не** управляется chart. Создайте его один раз
через `kubectl`, чтобы настоящие значения никогда не попадали в Git.

> **Адреса API и документации во время работы:** текущие образы `multica-web`
> читают `REMOTE_API_URL` и `DOCS_URL` при запуске Next.js, поэтому смена
> этих адресов не требует пересборки веб-приложения. Chart по умолчанию
> направляет `REMOTE_API_URL` на Service сервера этого выпуска.
> `frontend.compatibility.backendAlias` нужен только старым образам,
> в которые `REMOTE_API_URL=http://backend:8080` встраивался при сборке.

> **Требования:** настроенные для целевого кластера `kubectl` и `helm`
> (v3.13+ для `--take-ownership` или v4+), Ingress-контроллер Traefik / NGINX
> и стандартный StorageClass.

<a id="step-1--point-hostnames-at-the-cluster"></a>

### Шаг 1 — направление доменных имён на кластер

По умолчанию используются `multica.dev.lan` для веб-приложения
и `api.multica.dev.lan` для сервера. Выберите способ:

- **`/etc/hosts`** на каждой машине, которой нужен доступ: ноутбуках разработчиков и машине демона:

  ```text
  192.168.1.206  multica.dev.lan api.multica.dev.lan
  ```

  Замените `192.168.1.206` IP-адресом узла, на котором доступен Service Ingress-контроллера.

- **Локальный DNS**, например Pi-hole или Unbound: добавьте A-записи обоих имён на IP Ingress кластера.

Для других имён переопределите при установке значения из [шага 4](#step-4--install-the-chart):
`ingress.frontend.host`, `ingress.backend.host`, а также `backend.config.appUrl`,
`backend.config.frontendOrigin`, `backend.config.localUploadBaseUrl`
и `backend.config.googleRedirectUri`.

<a id="step-2--create-the-namespace"></a>

### Шаг 2 — создание пространства имён

```bash
kubectl create namespace multica
```

<a id="step-3--create-the-multica-secrets-secret"></a>

### Шаг 3 — создание Secret `multica-secrets`

Chart обращается к Secret по имени. Создайте его один раз со случайными значениями:

```bash
kubectl -n multica create secret generic multica-secrets \
  --from-literal=JWT_SECRET="$(openssl rand -hex 32)" \
  --from-literal=POSTGRES_PASSWORD="$(openssl rand -hex 16)" \
  --from-literal=RESEND_API_KEY="" \
  --from-literal=GOOGLE_CLIENT_SECRET="" \
  --from-literal=CLOUDFRONT_PRIVATE_KEY="" \
  --from-literal=MULTICA_DEV_VERIFICATION_CODE=""
```

Необязательные значения пока оставьте пустыми: их можно заполнить позже,
см. [шаг 5 — вход](#step-5--log-in).

<a id="step-4--install-the-chart"></a>

### Шаг 4 — установка chart

```bash
helm install multica oci://ghcr.io/multica-ai/charts/multica \
  --version <chart-version> \
  -n multica
```

Версия опубликованного chart получается удалением начальной `v` из Git-тега.
Например, тег выпуска `v0.3.5` публикует chart `0.3.5`, который по умолчанию
использует серверный и веб-образы `v0.3.5`.

Для переопределения стандартных настроек выгрузите values, отредактируйте
и передайте с `-f`:

```bash
helm show values oci://ghcr.io/multica-ai/charts/multica \
  --version <chart-version> > my-values.yaml
# edit my-values.yaml — e.g. change ingress hosts, image tags, resource limits
helm install multica oci://ghcr.io/multica-ai/charts/multica \
  --version <chart-version> \
  -n multica \
  -f my-values.yaml
```

При разработке из рабочей копии используйте локальный путь:

```bash
helm install multica deploy/helm/multica -n multica
```

Если серверу нужны сервисы с сертификатами внутреннего центра сертификации,
например собственная Gitea, задайте `backend.extraCACerts.configMap`.
См. [Расширенная настройка → Частные центры сертификации](SELF_HOSTING_ADVANCED.ru.md#private-ca-certificates-optional).

<a id="live-doc-co-editing-optional"></a>

#### Совместное редактирование документов (необязательно)

`collab.enabled` по умолчанию выключен: chart создаёт прежний набор ресурсов.
Включение запускает один pod `multica-collab` и направляет сервер к нему.
Сначала добавьте общий секрет в `multica-secrets`, затем обновите установку:

```bash
kubectl -n multica patch secret multica-secrets --type=merge \
  -p "{\"stringData\":{\"COLLAB_SECRET\":\"$(openssl rand -hex 32)\"}}"
helm upgrade multica oci://ghcr.io/multica-ai/charts/multica \
  --version <chart-version> \
  -n multica \
  -f my-values.yaml \
  --set collab.enabled=true
```

Ingress менять не нужно: редакторы открывают `/collab` на хосте сервера,
который перенаправляет запрос в collab, с теми же настройками WebSocket,
что у `/ws`. Collab всегда работает ровно в одной реплике с заменой
через `Recreate`, поскольку открытые документы живут в памяти этого процесса.
`collab.config.cdnDomain` определяется по настройкам хранилища сервера.
Задавайте его отдельно, только если ссылки на загруженные файлы
перестали превращаться в карточки в совместно редактируемых документах.

Наблюдайте за запуском pod:

```bash
kubectl -n multica get pods -w
```

В новом кластере сервер несколько минут может быть `Running`, но не `Ready`,
пока ждёт PostgreSQL и выполняет миграции. startupProbe учитывает это,
поэтому pod не должен перезапускаться. После перехода в `Ready` миграции
завершены, а `/healthz` отвечает успешно:

```bash
curl -H "Host: api.multica.dev.lan" http://<ingress-ip>/healthz
# {"status":"ok","checks":{"db":"ok","migrations":"ok"}}
```

Затем откройте http://multica.dev.lan в браузере.

<a id="step-5--log-in"></a>

### Шаг 5 — вход

Chart по умолчанию задаёт `APP_ENV=production` через
`backend.config.appEnv` в `values.yaml`. Фиксированного кода подтверждения нет.
Доступны те же три способа, что в Docker:

- **Рекомендуется для производственной установки:** добавьте настоящий ключ Resend в Secret и перезапустите сервер:

  ```bash
  kubectl -n multica patch secret multica-secrets --type=merge \
    -p '{"stringData":{"RESEND_API_KEY":"re_xxx"}}'
  kubectl -n multica rollout restart deploy/multica-backend
  ```

  Настоящие коды придут на введённый email. См. [Расширенная настройка → Почта](SELF_HOSTING_ADVANCED.ru.md#email-required-for-authentication).

- **Без настроенной почты:** код генерируется сервером и выводится в журнал pod; ищите `[DEV] Verification code for ...:`. Подходит для разовой проверки.

  ```bash
  kubectl -n multica logs -f deploy/multica-backend | grep "Verification code"
  ```

- **Детерминированные локальные или закрытые тесты:** задайте `backend.config.appEnv: development` (либо `dev`, `local`, `test`) в values и `MULTICA_DEV_VERIFICATION_CODE=888888` в Secret, затем выполните `helm upgrade` и перезапуск. Для любого другого `APP_ENV`, включая пустое и `production`, фиксированный код игнорируется.

  ```bash
  helm upgrade multica oci://ghcr.io/multica-ai/charts/multica \
    --version <chart-version> \
    -n multica \
    -f my-values.yaml --set backend.config.appEnv=development
  kubectl -n multica patch secret multica-secrets --type=merge \
    -p '{"stringData":{"MULTICA_DEV_VERIFICATION_CODE":"888888"}}'
  kubectl -n multica rollout restart deploy/multica-backend
  ```

`ALLOW_SIGNUP`, `DISABLE_WORKSPACE_CREATION`, `WORKSPACE_CREATION_ALLOWED_EMAILS`,
`ACCESS_ALLOWED_EMAILS` и `GOOGLE_CLIENT_ID` также задаются в `backend.config.*`
файла `values.yaml`: как `allowSignup`, `disableWorkspaceCreation`,
`workspaceCreationAllowedEmails`, `accessAllowedEmails` и `googleClientId`.
После `helm upgrade` серверный pod автоматически заменяется из-за смены
хеша ConfigMap. Веб-интерфейс читает `allowSignup`, `disableWorkspaceCreation`
и `googleClientId` из `/api/config` во время работы, поэтому пересборка
не нужна. `workspaceCreationAllowedEmails` и `accessAllowedEmails`
читаются только сервером и не раскрываются через `/api/config`.

> **Предупреждение:** **не** задавайте `MULTICA_DEV_VERIFICATION_CODE`
> на публично доступной установке: знающий email сможет войти с этим кодом.

<a id="step-6--install-cli--start-daemon"></a>

### Шаг 6 — установка CLI и запуск демона

Демон работает на локальной машине, а не в кластере. Установите CLI
и ИИ-агента по [шагу 3](#step-3--install-cli--start-daemon),
затем направьте CLI на доменные имена Ingress:

```bash
multica setup self-host \
  --server-url http://api.multica.dev.lan \
  --app-url http://multica.dev.lan
```

На машине демона должны быть те же записи `/etc/hosts` или DNS,
что в [шаге 1](#step-1--point-hostnames-at-the-cluster).

<a id="updating"></a>

### Обновление

Для получения свежих образов без смены версии chart, если values
по-прежнему использует изменяемый тег `latest`:

```bash
kubectl -n multica rollout restart deploy/multica-backend deploy/multica-frontend
```

Для перехода на конкретный выпуск Multica используйте соответствующую
версию chart. Опубликованный chart по умолчанию задаёт образы
с совпадающим Git-тегом:

```bash
helm upgrade multica oci://ghcr.io/multica-ai/charts/multica \
  --version <chart-version> \
  -n multica \
  -f my-values.yaml
```

Для независимого переопределения образов задайте теги в values:

```yaml
images:
  backend:
    tag: v0.2.4
  frontend:
    tag: v0.2.4
```

Затем выполните ту же команду обновления с `-f my-values.yaml`:

```bash
helm upgrade multica oci://ghcr.io/multica-ai/charts/multica \
  --version <chart-version> \
  -n multica \
  -f my-values.yaml
```

Для отката неудачного обновления:

```bash
helm -n multica rollback multica
```

> **Откат после появления гостей.** Выпуски до поддержки гостей считают
> гостя полноправным участником. Поэтому после появления гостя или ожидающего
> приглашения гостя откатывайтесь только на выпуск с безопасным откатом
> для гостей: MUL-9714, первый выпуск с [#11055](https://github.com/multica-ai/multica/pull/11055),
> или новее. Этот выпуск также отклоняет неизвестные роли, поэтому на него
> можно откатиться из будущих выпусков с новыми ролями. Откатывайте только
> приложение: сохраняйте схему базы и не выполняйте миграции вниз.
> Обратная миграция гостей (`699`) удаляет проекты ожидающих приглашений гостей.

> **Переход с `v0.3.4` на `v0.3.5+` завершается `refusing to drop legacy daily rollups: ...`?**
> Начиная с MUL-2957 команда `migrate up` автоматически выполняет идемпотентное
> заполнение по месячным срезам перед миграцией `103`, поэтому для обычного
> обновления достаточно `helm upgrade` и замены сервера. Если используется
> бинарный файл до MUL-2957 или автоматический обработчик не сработал,
> выполните отдельное заполнение той же базы
> (`kubectl -n multica exec deploy/multica-backend -- ./backfill_task_usage_hourly --sleep-between-slices=2s`),
> затем перезапустите сервер для повторного применения миграций.
> Полное восстановление описано в [Расширенная настройка → Агрегация панели использования](SELF_HOSTING_ADVANCED.ru.md#usage-dashboard-rollup).

<a id="tearing-down"></a>

### Удаление установки

```bash
# Remove the workloads but keep the PVCs and the Secret
helm -n multica uninstall multica

# Wipe everything, including PostgreSQL data and uploads
kubectl delete namespace multica
```

---

<a id="usage-dashboard-rollup"></a>

## Агрегация панели использования

Панели использования и сред выполнения читают производную таблицу
`task_usage_hourly`, заполняемую `rollup_task_usage_hourly()`.
Начиная с MUL-2957 сервер выполняет агрегацию **внутри процесса** каждой
реплики через планировщик на базе БД (`sys_cron_executions`). Новая собственная
установка не требует действий оператора, а комплектный образ
`pgvector/pgvector:pg17` работает без изменений. **Не** нужно заменять
его образом с `pg_cron`, регистрировать внешний cron, настраивать таймер
systemd или Kubernetes `CronJob`.

Несколько реплик сервера безопасны: каждая проверяет расписание раз в 30 секунд
и пытается забрать текущий пятиминутный план UTC. Уникальный ключ
`(job_name, scope_kind, scope_id, plan_time)` позволяет выиграть только одной.
Проверьте штатную работу:

> **Смарт-бот WeCom (企业微信) и число реплик.** В отличие от Slack и Lark,
> где исходящий HTTP-запрос может отправить любая реплика, единственный путь
> ответа смарт-бота WeCom — длительное соединение WebSocket внутри процесса
> реплики, владеющей арендой бота. Доставка ответа, созданного на *другой*
> реплике, зависит от ретранслятора событий:
>
> - **Шардированный или двойной режим (`REDIS_URL` задан, стандартно при Redis):** ответ или входящее уведомление передаётся владельцу аренды через ретранслятор и доставляется. WeCom поддерживает несколько реплик в этом режиме.
> - **Устаревший режим или отсутствие Redis:** ответ теряется, пользователь WeCom ничего не видит. В этой конфигурации запускайте сервер с WeCom в одной реплике.
>
> В **любом** режиме остаётся одно окно: ответ, созданный, когда *ни одна*
> реплика не держит активное соединение с ботом — все переподключаются, —
> не доставляется. Это **учитывается**: направившая ответ реплика затем
> проверяет, забрала ли какая-либо реплика доставку, и иначе увеличивает
> `multica_wecom_outbound_dropped_total{reason="no_live_connection"}`.
> Поэтому окно можно измерить на установке. Если редкая потеря ответа
> при переподключении неприемлема, одна реплика остаётся наиболее осторожным
> вариантом. Остальные компоненты, включая планировщик агрегации,
> безопасно работают в нескольких репликах.

```sql
SELECT plan_time, status, attempt, runner_id,
       error_code, error_msg, started_at, finished_at
  FROM sys_cron_executions
 WHERE job_name = 'rollup_task_usage_hourly'
 ORDER BY plan_time DESC
 LIMIT 20;
```

Полный справочник — семантика таблицы аудита, рекомендательная блокировка 4246,
команда отдельного заполнения, флаги и автоматический обработчик миграции
`v0.3.4 → v0.3.5+` — находится в [Расширенная настройка → Агрегация панели использования](SELF_HOSTING_ADVANCED.ru.md#usage-dashboard-rollup).

> **Переходите с `v0.3.4` на `v0.3.5+`?** Начиная с MUL-2957 `migrate up`
> автоматически выполняет идемпотентное заполнение по месячным срезам
> непосредственно перед миграцией `103`. Обновление завершается одним
> вызовом без отдельного действия оператора. Для бинарного файла до MUL-2957
> или сбоя обработчика из-за окружения выполните `backfill_task_usage_hourly`
> на той же базе и повторите обновление. См. [Расширенная настройка → Агрегация панели использования](SELF_HOSTING_ADVANCED.ru.md#usage-dashboard-rollup).

<a id="compatibility-paths-existing-deployments-only"></a>

### Совместимые варианты (только для существующих установок)

Внешние планировщики — **зарегистрированный в БД `pg_cron`, внешний cron,
таймер systemd или Kubernetes `CronJob`**, напрямую вызывающие
`SELECT rollup_task_usage_hourly()`, — были единственным вариантом до MUL-2957
и остаются поддерживаемым путём совместимости. Для новых установок
рекомендуется внутрипроцессный планировщик. SQL-функция сама удерживает
рекомендательную блокировку 4246, поэтому он и прежнее внешнее расписание
могут сосуществовать без двойной записи агрегатов.

Если производственная установка уже использует задание `pg_cron`,
безопасный порядок его отключения:

1. Подтвердите исправность внутрипроцессного планировщика хотя бы на одной реплике: в `sys_cron_executions` должны появляться свежие строки SUCCESS для `rollup_task_usage_hourly`:

   ```sql
   SELECT plan_time, status, runner_id, finished_at
     FROM sys_cron_executions
    WHERE job_name = 'rollup_task_usage_hourly'
      AND status = 'SUCCESS'
    ORDER BY plan_time DESC
    LIMIT 5;
   ```

2. Когда строки SUCCESS появляются по расписанию, снимите избыточное задание `pg_cron`:

   ```sql
   SELECT cron.unschedule('rollup_task_usage_hourly')
     FROM cron.job WHERE jobname = 'rollup_task_usage_hourly';
   ```

3. Оставьте само расширение `pg_cron`, если не уверены, что оно больше никому не нужно. Комплектный `pgvector/pgvector:pg17` **не** включает `pg_cron`, и стандартной установке Multica оно не требуется. Удаление `pg_cron` из собственного образа, где им пользуются другие приложения, — отдельное решение.

Внешние cron, таймеры systemd и Kubernetes `CronJob`, напрямую вызывающие
`SELECT rollup_task_usage_hourly()`, отключаются так же: после появления
стабильных SUCCESS от внутрипроцессного планировщика в `sys_cron_executions` внешнее задание избыточно.

<a id="stopping-services"></a>

## Остановка служб

Если использовали установочный скрипт:

```bash
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash -s -- --stop
```

Если клонировали репозиторий вручную:

```bash
# Stop the Docker Compose services (backend, frontend, database)
make selfhost-stop

# Stop the local daemon
multica daemon stop
```

<a id="switching-to-multica-cloud"></a>

## Переход на Multica Cloud

Чтобы переключить CLI с собственной установки на [Multica Cloud](https://multica.ai):

```bash
multica setup
```

Команда перенастраивает CLI на multica.ai, выполняет вход заново
и перезапускает демон. Перед перезаписью существующей конфигурации
появится запрос подтверждения.

> Локальные службы Docker не меняются. Остановите их отдельно, если они больше не нужны.

<a id="upgrading"></a>

## Обновление

```bash
docker compose -f docker-compose.selfhost.yml pull
docker compose -f docker-compose.selfhost.yml up -d
```

Для закрепления выпуска задайте в `.env` точный `MULTICA_IMAGE_TAG`,
например `v0.2.4`. Миграции выполняются автоматически при старте сервера.
Если тег GHCR ещё не опубликован, используйте `make selfhost-build`
или `docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml up -d --build`.

> **Переход с `v0.3.4` на `v0.3.5+` завершается `refusing to drop legacy daily rollups: ...`?**
> Это защита миграции `103`: она требует заполнить `task_usage_hourly`
> перед удалением старых дневных агрегатов. Начиная с MUL-2957 `migrate up`
> автоматически запускает заполнение перед `103`, поэтому достаточно одного
> вызова. Для бинарного файла до MUL-2957 или сбоя обработчика сначала
> выполните `backfill_task_usage_hourly` вручную, затем повторите обновление.
> Полные инструкции — в [Расширенная настройка → Агрегация панели использования](SELF_HOSTING_ADVANCED.ru.md#usage-dashboard-rollup).

> **После обновления или второго `make selfhost` сервер перезапускается с `password authentication failed for user "multica"`?**
> Старые `make selfhost` и `make selfhost-build` могли инициализировать PostgreSQL
> стандартным паролем вместо сгенерированного `POSTGRES_PASSWORD` из `.env`.
> После пересоздания контейнеров сервер получает отказ. Установите в БД
> пароль из `.env`; данные сохранятся:
>
> ```bash
> docker compose -f docker-compose.selfhost.yml up -d --wait postgres
> docker compose -f docker-compose.selfhost.yml exec -T postgres sh -c 'psql -v ON_ERROR_STOP=1 -v role="$POSTGRES_USER" -U "$POSTGRES_USER" -d postgres' <<'SQL'
> \getenv pw POSTGRES_PASSWORD
> ALTER USER :"role" WITH PASSWORD :'pw';
> SQL
> ```
>
> Затем перезапустите стек с файлами Compose своей установки.
> Для официальных образов (`make selfhost`):
>
> ```bash
> docker compose -f docker-compose.selfhost.yml up -d
> ```
>
> Для локально собранных образов (`make selfhost-build`) сохраните файл
> переопределений, чтобы восстановление использовало уже имеющиеся образы:
>
> ```bash
> docker compose -f docker-compose.selfhost.yml -f docker-compose.selfhost.build.yml up -d
> ```
>
> Команда подключается как `POSTGRES_USER` из `.env`. Если значение изменили
> после первого старта, сначала верните исходное имя: PostgreSQL сохраняет
> роль, с которой был инициализирован. Не исправляйте это через
> `docker compose down -v`: команда удаляет том базы данных.

---

<a id="manual-docker-compose-setup"></a>

## Ручная настройка Docker Compose

Если предпочитаете выполнять Compose-команды вручную вместо `make selfhost`:

```bash
git clone https://github.com/multica-ai/multica.git
cd multica
cp .env.example .env
```

Отредактируйте `.env` и обязательно задайте `JWT_SECRET`. Без него
Compose отказывается запускаться, а производственный сервер не стартует
со стандартным секретом разработки или известной заглушкой.

```bash
JWT_SECRET=$(openssl rand -hex 32)
```

Затем запустите службы:

```bash
docker compose -f docker-compose.selfhost.yml pull
docker compose -f docker-compose.selfhost.yml up -d
```

<a id="manual-cli-configuration"></a>

## Ручная настройка CLI

Для пошаговой настройки вместо `multica setup`:

```bash
# Point CLI to your local server
multica config set server_url http://localhost:8080
multica config set app_url http://localhost:3000

# Login (opens browser)
multica login

# Start the daemon
multica daemon start
```

Для производственного развёртывания с TLS:

```bash
multica config set app_url https://app.example.com
multica config set server_url https://api.example.com
multica login
multica daemon start
```

<a id="advanced-configuration"></a>

## Расширенная настройка

Переменные окружения, ручная установка без Docker, обратный прокси,
база данных и другие параметры описаны в [Руководстве по расширенной настройке](SELF_HOSTING_ADVANCED.ru.md).
